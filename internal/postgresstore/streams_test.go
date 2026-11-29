package postgresstore

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"logging-service/internal/authoriser"
	"logging-service/internal/logkeymanager"
	"logging-service/internal/logservice"

	"github.com/google/uuid"
)

func TestStreamLifecycleIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := newAPIKeyTestPool(t, ctx)
	applyAllTestMigrations(t, ctx, pool)
	store := New(pool)
	now := time.Now().UTC().Truncate(time.Second)
	owner, stranger := uuid.New(), uuid.New()

	stream, err := store.CreateStream(ctx, logkeymanager.Stream{
		AccountID: owner.String(), Name: "production", Description: "edge servers", CreatedAt: now,
	})
	if err != nil || stream.ID == uuid.Nil || stream.Name != "production" || stream.Description != "edge servers" ||
		!stream.CreatedAt.Equal(now) {
		t.Fatalf("created stream = %+v, error = %v", stream, err)
	}
	second, err := store.CreateStream(ctx, logkeymanager.Stream{AccountID: owner.String(), Name: "staging", CreatedAt: now.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}

	streams, err := store.GetStreamsByAccountID(ctx, owner)
	if err != nil || len(streams) != 2 || streams[0].ID != second.ID || streams[1].ID != stream.ID {
		t.Fatalf("owner streams = %+v, error = %v", streams, err)
	}
	if streams, err := store.GetStreamsByAccountID(ctx, stranger); err != nil || len(streams) != 0 {
		t.Fatalf("stranger streams = %+v, error = %v", streams, err)
	}
	if _, err := store.GetStream(ctx, stranger, stream.ID); !errors.Is(err, logkeymanager.ErrStreamNotFound) {
		t.Fatalf("stranger read the stream: %v", err)
	}

	newKey := func(account uuid.UUID, streamID uuid.UUID, hash string) (logkeymanager.LogKey, error) {
		return store.CreateLogKey(ctx, logkeymanager.LogKey{
			AccountID: account.String(), StreamID: streamID, Name: hash, Scopes: []string{"read", "write"},
			CreatedAt: now, ExpiresAt: now.Add(time.Hour), RateLimitWindow: 60, RateLimitMax: 100,
		}, hash)
	}
	keyOne, err := newKey(owner, stream.ID, "hash-one")
	if err != nil {
		t.Fatal(err)
	}
	keyTwo, err := newKey(owner, stream.ID, "hash-two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newKey(owner, second.ID, "hash-other-stream"); err != nil {
		t.Fatal(err)
	}
	for name, attempt := range map[string]func() error{
		"another account's stream": func() error { _, err := newKey(stranger, stream.ID, "hash-stolen"); return err },
		"unknown stream":           func() error { _, err := newKey(owner, uuid.New(), "hash-unknown"); return err },
	} {
		if err := attempt(); !errors.Is(err, logkeymanager.ErrStreamNotFound) {
			t.Fatalf("key on %s: error = %v, want ErrStreamNotFound", name, err)
		}
	}
	// The schema itself rejects a key whose account does not own its stream.
	if _, err := pool.Exec(ctx,
		`INSERT INTO api_keys (account_id, stream_id, key, exp, rate_limit_window, rate_limit_max)
		 VALUES ($1, $2, 'forced', 1, 1, 1)`, stranger.String(), stream.ID); err == nil {
		t.Fatal("database accepted a key for another account's stream")
	}

	keys, err := store.GetLogKeysByStreamID(ctx, owner, stream.ID)
	if err != nil || len(keys) != 2 || keys[0].StreamID != stream.ID || keys[1].StreamID != stream.ID {
		t.Fatalf("stream keys = %+v, error = %v", keys, err)
	}
	if keys, err := store.GetLogKeysByStreamID(ctx, stranger, stream.ID); err != nil || len(keys) != 0 {
		t.Fatalf("stranger saw stream keys: %+v, %v", keys, err)
	}
	credentials, err := store.GetAPIKeyCredentials(ctx, "hash-one")
	if err != nil || credentials.StreamID != stream.ID || credentials.KeyID != keyOne.ID || credentials.AccountID != owner.String() {
		t.Fatalf("credentials = %+v, error = %v", credentials, err)
	}

	logEntry := logservice.Log{
		ID: uuid.New(), AccountID: owner.String(), KeyID: keyOne.ID, StreamID: stream.ID, Log: "kept", CreatedAt: now,
	}
	if err := store.WriteLog(ctx, logEntry); err != nil {
		t.Fatal(err)
	}
	service := logservice.New(store)
	if _, err := service.AccountStream(ctx, owner, stream.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AccountStream(ctx, stranger, stream.ID); !errors.Is(err, logservice.ErrStreamNotFound) {
		t.Fatalf("stranger resolved the stream: %v", err)
	}

	if err := store.SoftDeleteStream(ctx, stranger, stream.ID); !errors.Is(err, logkeymanager.ErrStreamNotFound) {
		t.Fatalf("stranger deleted the stream: %v", err)
	}
	if _, err := store.GetAPIKeyCredentials(ctx, "hash-one"); err != nil {
		t.Fatalf("failed deletion affected keys: %v", err)
	}
	if err := store.SoftDeleteStream(ctx, owner, stream.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SoftDeleteStream(ctx, owner, stream.ID); !errors.Is(err, logkeymanager.ErrStreamNotFound) {
		t.Fatalf("repeated deletion error = %v", err)
	}
	if _, err := store.GetStream(ctx, owner, stream.ID); !errors.Is(err, logkeymanager.ErrStreamNotFound) {
		t.Fatalf("deleted stream is still readable: %v", err)
	}
	if streams, err := store.GetStreamsByAccountID(ctx, owner); err != nil || len(streams) != 1 || streams[0].ID != second.ID {
		t.Fatalf("streams after deletion = %+v, error = %v", streams, err)
	}
	for _, hash := range []string{"hash-one", "hash-two"} {
		if _, err := store.GetAPIKeyCredentials(ctx, hash); !errors.Is(err, authoriser.ErrInvalidAPIKey) {
			t.Fatalf("key %s survived stream deletion: %v", hash, err)
		}
	}
	if _, err := store.GetAPIKeyCredentials(ctx, "hash-other-stream"); err != nil {
		t.Fatalf("deleting one stream deactivated another stream's key: %v", err)
	}
	keyTwoAfter, err := store.GetLogKeyByID(ctx, keyTwo.ID)
	if err != nil || !keyTwoAfter.SoftDeleted || keyTwoAfter.DeactivatedAt == nil {
		t.Fatalf("stream deletion did not record key deactivation: %+v, %v", keyTwoAfter, err)
	}
	if _, err := newKey(owner, stream.ID, "hash-after-delete"); !errors.Is(err, logkeymanager.ErrStreamNotFound) {
		t.Fatalf("key created on a deleted stream: %v", err)
	}
	if _, err := service.AccountStream(ctx, owner, stream.ID); !errors.Is(err, logservice.ErrStreamNotFound) {
		t.Fatalf("deleted stream is readable by its account: %v", err)
	}
	var kept int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM logs WHERE stream_id = $1`, stream.ID).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("logs kept after soft deletion = %d, error = %v", kept, err)
	}
}

func TestFollowReceivesLogsFromPostgresNotifications(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := newAPIKeyTestPool(t, ctx)
	applyAllTestMigrations(t, ctx, pool)
	store := New(pool)

	notifierCtx, stopNotifier := context.WithCancel(ctx)
	notifier := NewLogNotifier(pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	notifierDone := make(chan struct{})
	go func() {
		defer close(notifierDone)
		notifier.Run(notifierCtx)
	}()
	defer func() {
		stopNotifier()
		<-notifierDone
	}()
	service := logservice.New(store, logservice.WithNotifier(notifier))

	account := uuid.NewString()
	followed := logservice.StreamRef{AccountID: account, StreamID: insertTestStream(t, ctx, pool, account)}
	quiet := logservice.StreamRef{AccountID: account, StreamID: insertTestStream(t, ctx, pool, account)}
	received := make(chan string, 10)
	followCtx, stopFollow := context.WithCancel(ctx)
	defer stopFollow()
	go service.Follow(followCtx, followed, logservice.LogCursor{CreatedAt: time.Now().UTC()}, logservice.FollowOptions{
		// Far longer than the test: only a notification can deliver in time.
		Interval: time.Minute,
	}, func(logs []logservice.Log) error {
		for _, entry := range logs {
			received <- entry.Log
		}
		return nil
	})

	write := func(stream logservice.StreamRef, message string) {
		t.Helper()
		if err := store.WriteLog(ctx, logservice.Log{
			ID: uuid.New(), AccountID: account, KeyID: uuid.New(), StreamID: stream.StreamID,
			Log: message, CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(quiet, "other stream")
	write(followed, "first")
	select {
	case got := <-received:
		if got != "first" {
			t.Fatalf("received %q, want the followed stream's log", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("log was not delivered through the notification")
	}
	write(followed, "second")
	select {
	case got := <-received:
		if got != "second" {
			t.Fatalf("received %q, want second", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second log was not delivered through the notification")
	}
}
