package logservice

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type memoryLogs struct {
	mu     sync.Mutex
	logs   []Log
	active bool
}

func (m *memoryLogs) add(entry Log) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, entry)
}

func (m *memoryLogs) WriteLog(_ context.Context, entry Log) error {
	m.add(entry)
	return nil
}

func (m *memoryLogs) ReadLogsPaginated(context.Context, StreamRef, int, LogCursor) ([]Log, error) {
	return nil, nil
}

func (m *memoryLogs) ReadLogsAfter(_ context.Context, stream StreamRef, after LogCursor, limit int) ([]Log, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var matches []Log
	for _, entry := range m.logs {
		if entry.StreamID == stream.StreamID && entry.AccountID == stream.AccountID &&
			cursorBefore(after, LogCursor{ID: entry.ID, CreatedAt: entry.CreatedAt}) {
			matches = append(matches, entry)
		}
	}
	slices.SortFunc(matches, func(a, b Log) int {
		if cursorBefore(LogCursor{ID: a.ID, CreatedAt: a.CreatedAt}, LogCursor{ID: b.ID, CreatedAt: b.CreatedAt}) {
			return -1
		}
		return 1
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches, nil
}

func (m *memoryLogs) StreamActive(context.Context, StreamRef) (bool, error) {
	return m.active, nil
}

func (*memoryLogs) DeleteLog(context.Context, uuid.UUID, StreamRef) error { return nil }

func (*memoryLogs) DeleteLogsByStream(context.Context, StreamRef) error { return nil }

type fakeNotifier struct{ wake chan struct{} }

func (n fakeNotifier) Subscribe(uuid.UUID) (<-chan struct{}, func()) {
	return n.wake, func() {}
}

type followResult struct {
	messages chan string
	done     chan error
}

func startFollow(
	t *testing.T,
	service *Service,
	stream StreamRef,
	after LogCursor,
	revalidate func(context.Context) error,
) followResult {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	result := followResult{messages: make(chan string, 100), done: make(chan error, 1)}
	go func() {
		result.done <- service.Follow(ctx, stream, after, FollowOptions{
			Interval:   10 * time.Millisecond,
			Revalidate: revalidate,
		}, func(logs []Log) error {
			for _, entry := range logs {
				result.messages <- entry.Log
			}
			return nil
		})
	}()
	return result
}

func (r followResult) next(t *testing.T) string {
	t.Helper()
	select {
	case message := <-r.messages:
		return message
	case err := <-r.done:
		t.Fatalf("follow ended early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a log")
	}
	return ""
}

func (r followResult) expectNothing(t *testing.T) {
	t.Helper()
	select {
	case message := <-r.messages:
		t.Fatalf("unexpected log %q", message)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestFollowSendsLogsInOrderOnlyOnceAndOnlyForItsStream(t *testing.T) {
	account := uuid.NewString()
	stream := StreamRef{AccountID: account, StreamID: uuid.New()}
	other := StreamRef{AccountID: account, StreamID: uuid.New()}
	logs := &memoryLogs{}
	start := time.Now().UTC()
	logs.add(Log{ID: uuid.New(), AccountID: account, StreamID: stream.StreamID, Log: "before", CreatedAt: start.Add(-time.Minute)})
	logs.add(Log{ID: uuid.New(), AccountID: account, StreamID: stream.StreamID, Log: "first", CreatedAt: start.Add(time.Second)})
	logs.add(Log{ID: uuid.New(), AccountID: account, StreamID: other.StreamID, Log: "other stream", CreatedAt: start.Add(time.Second)})
	wake := make(chan struct{}, 1)
	service := New(logs, WithNotifier(fakeNotifier{wake}))

	follow := startFollow(t, service, stream, LogCursor{CreatedAt: start}, nil)
	if got := follow.next(t); got != "first" {
		t.Fatalf("first log = %q", got)
	}

	logs.add(Log{ID: uuid.New(), AccountID: account, StreamID: stream.StreamID, Log: "second", CreatedAt: start.Add(2 * time.Second)})
	wake <- struct{}{}
	if got := follow.next(t); got != "second" {
		t.Fatalf("second log = %q", got)
	}
	follow.expectNothing(t)
}

func TestFollowDeliversLogsThatCommitOutOfOrder(t *testing.T) {
	account := uuid.NewString()
	stream := StreamRef{AccountID: account, StreamID: uuid.New()}
	logs := &memoryLogs{}
	start := time.Now().UTC()
	logs.add(Log{ID: uuid.New(), AccountID: account, StreamID: stream.StreamID, Log: "newer", CreatedAt: start.Add(time.Second)})

	follow := startFollow(t, New(logs), stream, LogCursor{CreatedAt: start}, nil)
	if got := follow.next(t); got != "newer" {
		t.Fatalf("log = %q", got)
	}
	// Timestamped earlier but only visible now.
	logs.add(Log{ID: uuid.New(), AccountID: account, StreamID: stream.StreamID, Log: "late", CreatedAt: start.Add(500 * time.Millisecond)})
	if got := follow.next(t); got != "late" {
		t.Fatalf("log = %q", got)
	}
	// Older than where the follower started: the client already has it.
	logs.add(Log{ID: uuid.New(), AccountID: account, StreamID: stream.StreamID, Log: "before start", CreatedAt: start.Add(-500 * time.Millisecond)})
	follow.expectNothing(t)
}

func TestFollowEndsWhenRevalidationFails(t *testing.T) {
	stream := StreamRef{AccountID: uuid.NewString(), StreamID: uuid.New()}
	revoked := errors.New("revoked")
	follow := startFollow(t, New(&memoryLogs{}), stream, LogCursor{CreatedAt: time.Now()},
		func(context.Context) error { return revoked })
	select {
	case err := <-follow.done:
		if !errors.Is(err, revoked) {
			t.Fatalf("error = %v, want %v", err, revoked)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("follow did not end")
	}
}

func TestAccountStreamReportsInactiveStreamsAsNotFound(t *testing.T) {
	accountID, streamID := uuid.New(), uuid.New()
	for _, active := range []bool{true, false} {
		stream, err := New(&memoryLogs{active: active}).AccountStream(t.Context(), accountID, streamID)
		if active && (err != nil || stream.StreamID != streamID || stream.AccountID != accountID.String()) {
			t.Fatalf("stream = %+v, error = %v", stream, err)
		}
		if !active && !errors.Is(err, ErrStreamNotFound) {
			t.Fatalf("error = %v, want ErrStreamNotFound", err)
		}
	}
	if _, err := New(&memoryLogs{active: true}).AccountStream(t.Context(), accountID, uuid.Nil); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("nil stream error = %v", err)
	}
}
