package postgresstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newAPIKeyTestPool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("POSTGRESSTORE_TEST_URL")
	if url == "" {
		t.Skip("set POSTGRESSTORE_TEST_URL to run PostgreSQL integration tests")
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	schemaName := fmt.Sprintf("api_keys_test_%d", time.Now().UnixNano())
	schema := pgx.Identifier{schemaName}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("clean up test schema: %v", err)
		}
	})
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schemaName
	testPool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(testPool.Close)
	return testPool
}

func applyTestMigration(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) {
	t.Helper()
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(migration)); err != nil {
		t.Fatalf("apply %s: %v", name, err)
	}
}

func applyAllTestMigrations(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, migration := range []string{
		"000001_create_logs.up.sql",
		"000002_rename_logs_message_to_log.up.sql",
		"000003_scope_logs_by_api_key.up.sql",
		"000004_create_streams.up.sql",
	} {
		applyTestMigration(t, ctx, pool, migration)
	}
}

func insertTestStream(t *testing.T, ctx context.Context, pool *pgxpool.Pool, accountID string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO streams (account_id, name) VALUES ($1, 'test stream') RETURNING id`, accountID,
	).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
