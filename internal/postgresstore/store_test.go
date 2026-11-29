package postgresstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"logging-service/internal/logkeymanager"
	"logging-service/internal/logservice"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStoreCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pool, err := pgxpool.New(context.Background(), "postgres://localhost:1/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := New(pool)

	tests := map[string]func() error{
		"store key": func() error { return store.StoreAPIKey(ctx, &APIKeyEntry{}) },
		"store log": func() error { return store.StoreLog(ctx, &LogEntry{}) },
		"write log": func() error { return store.WriteLog(ctx, logservice.Log{}) },
		"get logs": func() error {
			_, err := store.GetLogsByAccount(ctx, "account")
			return err
		},
		"get key": func() error {
			_, err := store.GetAPIKeyByAPIKeyHash(ctx, "hash")
			return err
		},
		"get credentials": func() error {
			_, err := store.GetAPIKeyCredentials(ctx, "hash")
			return err
		},
		"deactivate key": func() error { return store.SoftDeleteAPIKeyByAPIKeyHash(ctx, "hash") },
		"create managed key": func() error {
			_, err := store.CreateLogKey(ctx, logkeymanager.LogKey{}, "hash")
			return err
		},
		"get managed key": func() error {
			_, err := store.GetLogKeyByID(ctx, uuid.New())
			return err
		},
		"list managed keys": func() error {
			_, err := store.GetLogKeysByAccountID(ctx, uuid.New())
			return err
		},
		"soft delete managed key": func() error { return store.SoftDeleteLogKey(ctx, uuid.New()) },
		"create stream": func() error {
			_, err := store.CreateStream(ctx, logkeymanager.Stream{})
			return err
		},
		"get stream": func() error {
			_, err := store.GetStream(ctx, uuid.New(), uuid.New())
			return err
		},
		"list streams": func() error {
			_, err := store.GetStreamsByAccountID(ctx, uuid.New())
			return err
		},
		"list stream keys": func() error {
			_, err := store.GetLogKeysByStreamID(ctx, uuid.New(), uuid.New())
			return err
		},
		"soft delete stream": func() error { return store.SoftDeleteStream(ctx, uuid.New(), uuid.New()) },
		"stream active": func() error {
			_, err := store.StreamActive(ctx, logservice.StreamRef{})
			return err
		},
		"read logs after": func() error {
			_, err := store.ReadLogsAfter(ctx, logservice.StreamRef{}, logservice.LogCursor{}, 1)
			return err
		},
	}
	for name, operation := range tests {
		t.Run(name, func(t *testing.T) {
			if err := operation(); !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context cancellation, got %v", err)
			}
		})
	}
}

// A stream is a door: every key on it reads and writes the same logs, and
// streams and accounts stay apart.
func TestStreamKeysShareLogsAndStreamsStayIsolated(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := newAPIKeyTestPool(t, ctx)
	applyAllTestMigrations(t, ctx, pool)
	store := New(pool)
	accountID := uuid.NewString()
	streamA := logservice.StreamRef{AccountID: accountID, StreamID: insertTestStream(t, ctx, pool, accountID)}
	streamB := logservice.StreamRef{AccountID: accountID, StreamID: insertTestStream(t, ctx, pool, accountID)}
	otherAccount := uuid.NewString()
	other := logservice.StreamRef{AccountID: otherAccount, StreamID: insertTestStream(t, ctx, pool, otherAccount)}
	keyA1 := logservice.Identity{AccountID: accountID, KeyID: uuid.New(), StreamID: streamA.StreamID}
	keyA2 := logservice.Identity{AccountID: accountID, KeyID: uuid.New(), StreamID: streamA.StreamID}
	keyB := logservice.Identity{AccountID: accountID, KeyID: uuid.New(), StreamID: streamB.StreamID}
	now := time.Now().UTC().Truncate(time.Microsecond)
	write := func(identity logservice.Identity, message string, at time.Time) logservice.Log {
		entry := logservice.Log{
			ID: uuid.New(), AccountID: identity.AccountID, KeyID: identity.KeyID,
			StreamID: identity.StreamID, Log: message, CreatedAt: at,
		}
		if err := store.WriteLog(ctx, entry); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	a1 := write(keyA1, "a1", now)
	a2 := write(keyA2, "a2", now.Add(time.Second))
	a3 := write(keyA1, "a3", now.Add(2*time.Second))
	b := write(keyB, "b", now)
	otherLog := write(logservice.Identity{AccountID: otherAccount, KeyID: uuid.New(), StreamID: other.StreamID}, "other", now)

	service := logservice.New(store)
	page, next, err := service.PaginatedEgress(ctx, streamA, 2, logservice.LogCursor{})
	if err != nil || !next || len(page) != 2 || page[0].ID != a3.ID || page[1].ID != a2.ID {
		t.Fatalf("first page = %+v, next = %v, error = %v", page, next, err)
	}
	if page[0].KeyID != keyA1.KeyID || page[1].KeyID != keyA2.KeyID {
		t.Fatalf("logs do not record which key wrote them: %+v", page)
	}
	page, next, err = service.PaginatedEgress(ctx, streamA, 2, logservice.LogCursor{ID: a2.ID, CreatedAt: a2.CreatedAt})
	if err != nil || next || len(page) != 1 || page[0].ID != a1.ID {
		t.Fatalf("second page = %+v, next = %v, error = %v", page, next, err)
	}
	page, _, err = service.PaginatedEgress(ctx, streamB, 10, logservice.LogCursor{})
	if err != nil || len(page) != 1 || page[0].ID != b.ID {
		t.Fatalf("stream B page = %+v, error = %v", page, err)
	}
	// Same stream ID under another account must not leak logs.
	page, _, err = service.PaginatedEgress(ctx, logservice.StreamRef{AccountID: otherAccount, StreamID: streamA.StreamID}, 10, logservice.LogCursor{})
	if err != nil || len(page) != 0 {
		t.Fatalf("cross-account page = %+v, error = %v", page, err)
	}

	after, err := store.ReadLogsAfter(ctx, streamA, logservice.LogCursor{ID: a1.ID, CreatedAt: a1.CreatedAt}, 10)
	if err != nil || len(after) != 2 || after[0].ID != a2.ID || after[1].ID != a3.ID {
		t.Fatalf("logs after a1 = %+v, error = %v", after, err)
	}

	// A key can only delete within its own stream.
	if err := service.DeleteLog(ctx, a1.ID, keyB); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stream B key deleted stream A's log or got unexpected error: %v", err)
	}
	if err := service.DeleteLog(ctx, a1.ID, keyA2); err != nil {
		t.Fatalf("a sibling key could not delete a log on its stream: %v", err)
	}
	if err := service.DeleteLogsByStream(ctx, keyB); err != nil {
		t.Fatal(err)
	}
	page, _, err = service.PaginatedEgress(ctx, streamA, 10, logservice.LogCursor{})
	if err != nil || len(page) != 2 {
		t.Fatalf("stream A logs after stream B bulk deletion = %+v, error = %v", page, err)
	}
	if err := service.DeleteLogsByStream(ctx, keyA1); err != nil {
		t.Fatal(err)
	}
	page, _, err = service.PaginatedEgress(ctx, other, 10, logservice.LogCursor{})
	if err != nil || len(page) != 1 || page[0].ID != otherLog.ID {
		t.Fatalf("other account logs = %+v, error = %v", page, err)
	}
}

func TestStoreIntegration(t *testing.T) {
	url := os.Getenv("POSTGRESSTORE_TEST_URL")
	if url == "" {
		t.Skip("set POSTGRESSTORE_TEST_URL to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	schemaName := fmt.Sprintf("postgresstore_test_%d", time.Now().UnixNano())
	schema := pgx.Identifier{schemaName}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("clean up test schema: %v", err)
		}
	}()
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schemaName
	testPool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer testPool.Close()
	apply := func(name string) {
		t.Helper()
		sql, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := testPool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	apply("000001_create_logs.up.sql")
	apply("000001_create_logs.down.sql")
	var remainingTables int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables
		 WHERE table_schema = $1 AND table_name IN ('logs', 'api_keys')`,
		schemaName,
	).Scan(&remainingTables); err != nil {
		t.Fatal(err)
	}
	if remainingTables != 0 {
		t.Fatal("down migration left application tables behind")
	}
	apply("000001_create_logs.up.sql")
	apply("000002_rename_logs_message_to_log.up.sql")
	apply("000003_scope_logs_by_api_key.up.sql")
	apply("000004_create_streams.up.sql")
	apply("000004_create_streams.down.sql")
	var streamTables int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'streams'`,
		schemaName,
	).Scan(&streamTables); err != nil || streamTables != 0 {
		t.Fatalf("stream down migration left the table behind: %d, %v", streamTables, err)
	}
	apply("000004_create_streams.up.sql")
	store := New(testPool)
	streamID := insertTestStream(t, ctx, testPool, "account")

	now := time.Now().UTC().Truncate(time.Microsecond)
	hash := "hash' OR TRUE --"
	key := APIKeyEntry{
		AccountID: "account", StreamID: streamID, Name: "primary", Key: hash, CreatedAt: now,
		Scopes: []string{"write", "read"},
		Exp:    now.Add(time.Hour).Unix(), RateLimitWindow: 60, RateLimitMax: 100,
	}
	if err := store.StoreAPIKey(ctx, &key); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetAPIKeyByAPIKeyHash(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == uuid.Nil || got.AccountID != key.AccountID || got.StreamID != streamID || got.Name != "primary" ||
		got.Key != hash ||
		!got.CreatedAt.Equal(now) || got.Exp != key.Exp ||
		got.RateLimitWindow != 60 || got.RateLimitMax != 100 ||
		got.DeactivatedAt != nil || got.DeactivatedBy != nil || got.SoftDeleted {
		t.Fatalf("unexpected active key: %+v", got)
	}
	if !slices.Equal(got.Scopes, key.Scopes) {
		t.Fatalf("key scopes = %v, want %v", got.Scopes, key.Scopes)
	}
	assertNotFound := func(hash string) {
		t.Helper()
		entry, err := store.GetAPIKeyByAPIKeyHash(ctx, hash)
		if entry != nil || !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("expected no active key, got entry=%+v err=%v", entry, err)
		}
	}
	assertNotFound("missing")
	key.Key = "expired"
	key.Exp = now.Add(-time.Second).Unix()
	if err := store.StoreAPIKey(ctx, &key); err != nil {
		t.Fatal(err)
	}
	assertNotFound("expired")
	for _, hash := range []string{"soft-deleted", "timestamp-deactivated"} {
		key.Key, key.Exp = hash, now.Add(time.Hour).Unix()
		if err := store.StoreAPIKey(ctx, &key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE api_keys SET soft_deleted = TRUE WHERE key = 'soft-deleted'`); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE api_keys SET deactivated_at = now() WHERE key = 'timestamp-deactivated'`); err != nil {
		t.Fatal(err)
	}
	assertNotFound("soft-deleted")
	assertNotFound("timestamp-deactivated")
	if err := store.SoftDeleteAPIKeyByAPIKeyHash(ctx, "missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected missing deactivation error, got %v", err)
	}
	if err := store.SoftDeleteAPIKeyByAPIKeyHash(ctx, hash); err != nil {
		t.Fatal(err)
	}
	var first, second time.Time
	if err := testPool.QueryRow(ctx, `SELECT deactivated_at FROM api_keys WHERE key = $1`, hash).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := store.SoftDeleteAPIKeyByAPIKeyHash(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `SELECT deactivated_at FROM api_keys WHERE key = $1`, hash).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if !first.Equal(second) {
		t.Fatal("repeated deactivation changed the original timestamp")
	}
	assertNotFound(hash)

	if err := store.StoreLog(ctx, &LogEntry{
		ID: uuid.New(), AccountID: "other", StreamID: uuid.New(), KeyID: uuid.New(), Log: "hidden", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.WriteLog(ctx, logservice.Log{
			ID: uuid.New(), AccountID: "account", StreamID: streamID, KeyID: uuid.New(), Log: fmt.Sprintf("log %d", i),
			CreatedAt: now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := store.GetLogsByAccount(ctx, "account")
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 || logs[0].Log != "log 1" || logs[1].Log != "log 0" ||
		logs[0].ID == uuid.Nil || logs[1].ID == uuid.Nil || logs[0].ID == logs[1].ID {
		t.Fatalf("unexpected account logs: %+v", logs)
	}
}
