package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"logging-service/internal/authoriser"
	"logging-service/internal/logservice"
	"logging-service/internal/tokenhandler"

	"github.com/google/uuid"
)

// streamStore is an in-memory log store whose active streams are explicit.
type streamStore struct {
	mu     sync.Mutex
	logs   []logservice.Log
	active map[logservice.StreamRef]bool
}

func newStreamStore(streams ...logservice.StreamRef) *streamStore {
	store := &streamStore{active: map[logservice.StreamRef]bool{}}
	for _, stream := range streams {
		store.active[stream] = true
	}
	return store
}

func (s *streamStore) WriteLog(_ context.Context, entry logservice.Log) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, entry)
	return nil
}

func (s *streamStore) forStream(stream logservice.StreamRef) []logservice.Log {
	s.mu.Lock()
	defer s.mu.Unlock()
	var logs []logservice.Log
	for _, entry := range s.logs {
		if entry.AccountID == stream.AccountID && entry.StreamID == stream.StreamID {
			logs = append(logs, entry)
		}
	}
	return logs
}

func (s *streamStore) ReadLogsPaginated(_ context.Context, stream logservice.StreamRef, _ int, _ logservice.LogCursor) ([]logservice.Log, error) {
	logs := s.forStream(stream)
	slices.Reverse(logs)
	return logs, nil
}

func (s *streamStore) ReadLogsAfter(_ context.Context, stream logservice.StreamRef, after logservice.LogCursor, _ int) ([]logservice.Log, error) {
	var logs []logservice.Log
	for _, entry := range s.forStream(stream) {
		if entry.CreatedAt.After(after.CreatedAt) {
			logs = append(logs, entry)
		}
	}
	return logs, nil
}

func (s *streamStore) StreamActive(_ context.Context, stream logservice.StreamRef) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[stream], nil
}

func (s *streamStore) setActive(stream logservice.StreamRef, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active[stream] = active
}

func (*streamStore) DeleteLog(context.Context, uuid.UUID, logservice.StreamRef) error { return nil }

func (*streamStore) DeleteLogsByStream(context.Context, logservice.StreamRef) error { return nil }

type wakeNotifier struct{ wake chan struct{} }

func (n wakeNotifier) Subscribe(uuid.UUID) (<-chan struct{}, func()) { return n.wake, func() {} }

type accountStub struct {
	mu        sync.Mutex
	tokens    map[string]uuid.UUID
	expiry    time.Time
	suspended bool
}

func (a *accountStub) Verify(token string) (uuid.UUID, error) {
	id, _, err := a.VerifyWithExpiry(token)
	return id, err
}

func (a *accountStub) VerifyWithExpiry(token string) (uuid.UUID, time.Time, error) {
	id, ok := a.tokens[token]
	if !ok {
		return uuid.Nil, time.Time{}, tokenhandler.ErrInvalidToken
	}
	return id, a.expiry, nil
}

func (a *accountStub) GetActiveAccount(_ context.Context, id uuid.UUID) (tokenhandler.Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.suspended {
		return tokenhandler.Account{}, tokenhandler.ErrAccountIneligible
	}
	return tokenhandler.Account{ID: id}, nil
}

type liveFixture struct {
	server   *httptest.Server
	store    *streamStore
	accounts *accountStub
	stream   logservice.StreamRef
	identity authoriser.Authorization
	auth     *revocableAuthorizer
	wake     chan struct{}
}

type revocableAuthorizer struct {
	mu         sync.Mutex
	authorized authoriser.Authorization
	revoked    bool
}

func (r *revocableAuthorizer) Authorize(_ context.Context, apiKey string, _ authoriser.Scope) (authoriser.Authorization, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if apiKey != "good-key" || r.revoked {
		return authoriser.Authorization{}, nil
	}
	return r.authorized, nil
}

func (r *revocableAuthorizer) revoke() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revoked = true
}

func newLiveFixture(t *testing.T, maxFollowers int) *liveFixture {
	t.Helper()
	accountID := uuid.New()
	fixture := &liveFixture{
		stream: logservice.StreamRef{AccountID: accountID.String(), StreamID: uuid.New()},
		wake:   make(chan struct{}, 1),
	}
	fixture.store = newStreamStore(fixture.stream)
	fixture.accounts = &accountStub{
		tokens: map[string]uuid.UUID{"owner": accountID, "stranger": uuid.New()},
		expiry: time.Now().Add(time.Hour),
	}
	fixture.auth = &revocableAuthorizer{authorized: authoriser.Authorization{
		Authorized: true, AccountID: fixture.stream.AccountID, KeyID: uuid.New(), StreamID: fixture.stream.StreamID,
	}}
	router := NewRouter(
		logservice.New(fixture.store, logservice.WithNotifier(wakeNotifier{fixture.wake})),
		fixture.auth,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithAccountAuth(fixture.accounts, fixture.accounts),
		func(c *routerConfig) { c.followInterval, c.maxFollowers = 20*time.Millisecond, maxFollowers },
	)
	fixture.server = httptest.NewServer(router)
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *liveFixture) write(message string) {
	f.store.WriteLog(context.Background(), logservice.Log{
		ID: uuid.New(), AccountID: f.stream.AccountID, KeyID: f.auth.authorized.KeyID,
		StreamID: f.stream.StreamID, Log: message, CreatedAt: time.Now().UTC(),
	})
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

type sseEvent struct{ id, event, data string }

// connect opens a live stream and returns its events.
func (f *liveFixture) connect(t *testing.T, path string, header map[string]string) (*http.Response, <-chan sseEvent) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, f.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range header {
		request.Header.Set(key, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	events := make(chan sseEvent, 100)
	go func() {
		defer close(events)
		var current sseEvent
		scanner := bufio.NewScanner(response.Body)
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if current.event != "" {
					events <- current
				}
				current = sseEvent{}
			case strings.HasPrefix(line, "id: "):
				current.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				current.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				current.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return response, events
}

func nextEvent(t *testing.T, events <-chan sseEvent) sseEvent {
	t.Helper()
	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("stream ended")
		}
		return event
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return sseEvent{}
}

func logMessage(t *testing.T, event sseEvent) string {
	t.Helper()
	if event.event != "log" {
		t.Fatalf("event = %+v, want a log event", event)
	}
	var entry struct {
		Log string `json:"log"`
	}
	if err := json.Unmarshal([]byte(event.data), &entry); err != nil {
		t.Fatal(err)
	}
	return entry.Log
}

func TestLiveStreamWithAPIKey(t *testing.T) {
	fixture := newLiveFixture(t, 10)
	response, events := fixture.connect(t, "/logs/live", map[string]string{"X-API-Key": "good-key"})
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" ||
		response.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("status = %d, headers = %v", response.StatusCode, response.Header)
	}

	fixture.write("one")
	first := nextEvent(t, events)
	if got := logMessage(t, first); got != "one" || first.id == "" {
		t.Fatalf("first event = %+v", first)
	}
	fixture.write("two")
	if got := logMessage(t, nextEvent(t, events)); got != "two" {
		t.Fatalf("second log = %q", got)
	}

	// Resuming after the first event only replays what followed it.
	_, resumed := fixture.connect(t, "/logs/live", map[string]string{"X-API-Key": "good-key", "Last-Event-ID": first.id})
	if got := logMessage(t, nextEvent(t, resumed)); got != "two" {
		t.Fatalf("resumed log = %q, want two", got)
	}
}

func TestLiveStreamRequiresValidKeyAndCursor(t *testing.T) {
	fixture := newLiveFixture(t, 10)
	for name, tt := range map[string]struct {
		header map[string]string
		status int
	}{
		"no key":       {nil, http.StatusUnauthorized},
		"wrong key":    {map[string]string{"X-API-Key": "bad-key"}, http.StatusUnauthorized},
		"bad cursor":   {map[string]string{"X-API-Key": "good-key", "Last-Event-ID": "nonsense"}, http.StatusBadRequest},
		"cursor no id": {map[string]string{"X-API-Key": "good-key", "Last-Event-ID": time.Now().Format(time.RFC3339Nano) + "|x"}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			response, _ := fixture.connect(t, "/logs/live", tt.header)
			if response.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", response.StatusCode, tt.status)
			}
		})
	}
}

func TestLiveStreamEndsWhenKeyIsRevoked(t *testing.T) {
	fixture := newLiveFixture(t, 10)
	_, events := fixture.connect(t, "/logs/live", map[string]string{"X-API-Key": "good-key"})
	fixture.write("before")
	nextEvent(t, events)

	fixture.auth.revoke()
	closed := nextEvent(t, events)
	if closed.event != "close" || !strings.Contains(closed.data, "access_revoked") {
		t.Fatalf("event = %+v, want close with access_revoked", closed)
	}
}

func TestLiveStreamLimitsConcurrentStreamsPerAccount(t *testing.T) {
	fixture := newLiveFixture(t, 1)
	header := map[string]string{"X-API-Key": "good-key"}
	first, _ := fixture.connect(t, "/logs/live", header)
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", first.StatusCode)
	}
	second, _ := fixture.connect(t, "/logs/live", header)
	if second.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", second.StatusCode)
	}
	first.Body.Close()
	// The slot frees once the first client has gone.
	deadline := time.Now().Add(3 * time.Second)
	for {
		third, _ := fixture.connect(t, "/logs/live", header)
		if third.StatusCode == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slot was not released, status = %d", third.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAccountReadsOwnedStreamLogs(t *testing.T) {
	fixture := newLiveFixture(t, 10)
	fixture.write("hello")
	streamPath := "/logs/streams/" + fixture.stream.StreamID.String()
	bearer := func(token string) map[string]string { return map[string]string{"Authorization": "Bearer " + token} }

	for name, tt := range map[string]struct {
		path   string
		header map[string]string
		status int
	}{
		"owner":               {streamPath, bearer("owner"), http.StatusOK},
		"other account":       {streamPath, bearer("stranger"), http.StatusNotFound},
		"unknown stream":      {"/logs/streams/" + uuid.NewString(), bearer("owner"), http.StatusNotFound},
		"malformed stream":    {"/logs/streams/nope", bearer("owner"), http.StatusBadRequest},
		"no token":            {streamPath, nil, http.StatusUnauthorized},
		"invalid token":       {streamPath, bearer("forged"), http.StatusUnauthorized},
		"API key is no token": {streamPath, map[string]string{"X-API-Key": "good-key"}, http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, fixture.server.URL+tt.path, nil)
			for key, value := range tt.header {
				request.Header.Set(key, value)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, _ := io.ReadAll(response.Body)
			if response.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, tt.status, body)
			}
			if tt.status == http.StatusOK && !strings.Contains(string(body), `"hello"`) {
				t.Fatalf("body = %s", body)
			}
			if tt.status == http.StatusNotFound && strings.Contains(string(body), "hello") {
				t.Fatalf("other account saw the logs: %s", body)
			}
		})
	}
}

func TestAccountsCannotWriteOrDeleteWithoutAnAPIKey(t *testing.T) {
	fixture := newLiveFixture(t, 10)
	header := map[string]string{"Authorization": "Bearer owner"}
	for _, tt := range []struct{ method, path string }{
		{http.MethodPost, "/logs"},
		{http.MethodDelete, "/logs"},
		{http.MethodDelete, "/logs/streams/" + fixture.stream.StreamID.String()},
		{http.MethodPost, "/logs/streams/" + fixture.stream.StreamID.String()},
	} {
		request, _ := http.NewRequestWithContext(t.Context(), tt.method, fixture.server.URL+tt.path, strings.NewReader(`{"log":"x"}`))
		for key, value := range header {
			request.Header.Set(key, value)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode < 400 {
			t.Fatalf("%s %s status = %d, want an error", tt.method, tt.path, response.StatusCode)
		}
	}
	if logs := fixture.store.forStream(fixture.stream); len(logs) != 0 {
		t.Fatalf("account token changed logs: %+v", logs)
	}
}

func TestAccountLiveStream(t *testing.T) {
	fixture := newLiveFixture(t, 10)
	path := "/logs/streams/" + fixture.stream.StreamID.String() + "/live"
	_, events := fixture.connect(t, path, map[string]string{"Authorization": "Bearer owner"})
	fixture.write("from the account view")
	if got := logMessage(t, nextEvent(t, events)); got != "from the account view" {
		t.Fatalf("log = %q", got)
	}

	// Deleting the stream closes it.
	fixture.store.setActive(fixture.stream, false)
	closed := nextEvent(t, events)
	if closed.event != "close" || !strings.Contains(closed.data, "access_revoked") {
		t.Fatalf("event = %+v, want close with access_revoked", closed)
	}

	response, _ := fixture.connect(t, path, map[string]string{"Authorization": "Bearer stranger"})
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("stranger status = %d, want 404", response.StatusCode)
	}
}

func TestAccountLiveStreamEndsWhenTokenExpires(t *testing.T) {
	fixture := newLiveFixture(t, 10)
	fixture.accounts.expiry = time.Now().Add(300 * time.Millisecond)
	path := "/logs/streams/" + fixture.stream.StreamID.String() + "/live"
	_, events := fixture.connect(t, path, map[string]string{"Authorization": "Bearer owner"})
	closed := nextEvent(t, events)
	if closed.event != "close" || !strings.Contains(closed.data, "token_expired") {
		t.Fatalf("event = %+v, want close with token_expired", closed)
	}
}

func TestAccountRoutesAreAbsentWithoutAccountAuth(t *testing.T) {
	router := NewRouter(
		logservice.New(newStreamStore()),
		&revocableAuthorizer{},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	request := httptest.NewRequest(http.MethodGet, "/logs/streams/"+uuid.NewString(), nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", response.Code)
	}
}
