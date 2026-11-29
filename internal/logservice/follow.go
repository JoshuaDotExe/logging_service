package logservice

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	followBatchSize = 100
	// Logs are timestamped before they commit, so a row can become visible
	// slightly after a newer one. Each poll re-reads this window and drops
	// what was already sent.
	followOverlap = 2 * time.Second
)

// Notifier wakes followers when a log is written to a stream. Wake-ups are
// only hints: followers always read the logs from the database.
type Notifier interface {
	Subscribe(streamID uuid.UUID) (wake <-chan struct{}, cancel func())
}

type FollowOptions struct {
	// Interval is how often followers poll without a wake-up, call Revalidate
	// and, when idle, call Heartbeat.
	Interval time.Duration
	// Revalidate ends the follow when it returns an error, for example when
	// the credential that opened the stream is revoked.
	Revalidate func(ctx context.Context) error
	Heartbeat  func() error
}

// Follow sends every log written to the stream after the given cursor, in
// order, until ctx ends, emit fails or Revalidate rejects the stream.
func (s *Service) Follow(
	ctx context.Context,
	stream StreamRef,
	after LogCursor,
	options FollowOptions,
	emit func([]Log) error,
) error {
	if !validStream(stream) {
		return ErrUnauthorized
	}
	if options.Interval <= 0 {
		return fmt.Errorf("follow logs: interval must be positive")
	}

	var wake <-chan struct{}
	if s.notifier != nil {
		subscription, cancel := s.notifier.Subscribe(stream.StreamID)
		defer cancel()
		wake = subscription
	}
	ticker := time.NewTicker(options.Interval)
	defer ticker.Stop()

	cursor := after
	sent := map[uuid.UUID]time.Time{}
	firstPoll := true
	for {
		from := cursor
		if !firstPoll {
			// Re-read a short window for late commits, but never before the
			// position the follower was asked to start from.
			from = LogCursor{CreatedAt: cursor.CreatedAt.Add(-followOverlap)}
			if cursorBefore(from, after) {
				from = after
			}
		}
		firstPoll = false
		emitted := false
		for {
			logs, err := s.logs.ReadLogsAfter(ctx, stream, from, followBatchSize)
			if err != nil {
				return fmt.Errorf("follow logs: %w", err)
			}
			fresh := make([]Log, 0, len(logs))
			for _, entry := range logs {
				if _, seen := sent[entry.ID]; !seen {
					fresh = append(fresh, entry)
				}
			}
			if len(fresh) > 0 {
				if err := emit(fresh); err != nil {
					return err
				}
				emitted = true
				for _, entry := range fresh {
					sent[entry.ID] = entry.CreatedAt
					if position := (LogCursor{ID: entry.ID, CreatedAt: entry.CreatedAt}); cursorBefore(cursor, position) {
						cursor = position
					}
				}
			}
			if len(logs) < followBatchSize {
				break
			}
			last := logs[len(logs)-1]
			from = LogCursor{ID: last.ID, CreatedAt: last.CreatedAt}
		}
		for id, createdAt := range sent {
			if createdAt.Before(cursor.CreatedAt.Add(-2 * followOverlap)) {
				delete(sent, id)
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-ticker.C:
			if options.Revalidate != nil {
				if err := options.Revalidate(ctx); err != nil {
					return err
				}
			}
			if !emitted && options.Heartbeat != nil {
				if err := options.Heartbeat(); err != nil {
					return err
				}
			}
		}
	}
}

func cursorBefore(a, b LogCursor) bool {
	if a.CreatedAt.Equal(b.CreatedAt) {
		return a.ID.String() < b.ID.String()
	}
	return a.CreatedAt.Before(b.CreatedAt)
}
