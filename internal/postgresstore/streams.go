package postgresstore

import (
	"context"
	"errors"
	"fmt"

	"logging-service/internal/logkeymanager"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const streamColumns = `id, account_id, name, description, created_at`

func scanStream(row pgx.Row) (logkeymanager.Stream, error) {
	var stream logkeymanager.Stream
	err := row.Scan(&stream.ID, &stream.AccountID, &stream.Name, &stream.Description, &stream.CreatedAt)
	return stream, err
}

func (s *Store) CreateStream(ctx context.Context, stream logkeymanager.Stream) (logkeymanager.Stream, error) {
	created, err := scanStream(s.client.QueryRow(ctx,
		`INSERT INTO streams (account_id, name, description, created_at)
		 VALUES ($1, $2, $3, $4)
		 RETURNING `+streamColumns,
		stream.AccountID, stream.Name, stream.Description, stream.CreatedAt,
	))
	if err != nil {
		return logkeymanager.Stream{}, fmt.Errorf("create log stream: %w", err)
	}
	return created, nil
}

func (s *Store) GetStreamsByAccountID(ctx context.Context, accountID uuid.UUID) ([]logkeymanager.Stream, error) {
	rows, err := s.client.Query(ctx,
		`SELECT `+streamColumns+` FROM streams
		 WHERE account_id = $1 AND deleted_at IS NULL
		 ORDER BY created_at DESC, id DESC`,
		accountID.String(),
	)
	if err != nil {
		return nil, fmt.Errorf("query account log streams: %w", err)
	}
	defer rows.Close()
	streams := []logkeymanager.Stream{}
	for rows.Next() {
		stream, err := scanStream(rows)
		if err != nil {
			return nil, fmt.Errorf("scan account log stream: %w", err)
		}
		streams = append(streams, stream)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate account log streams: %w", err)
	}
	return streams, nil
}

func (s *Store) GetStream(ctx context.Context, accountID, id uuid.UUID) (logkeymanager.Stream, error) {
	stream, err := scanStream(s.client.QueryRow(ctx,
		`SELECT `+streamColumns+` FROM streams
		 WHERE id = $1 AND account_id = $2 AND deleted_at IS NULL`,
		id, accountID.String(),
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return logkeymanager.Stream{}, logkeymanager.ErrStreamNotFound
	}
	if err != nil {
		return logkeymanager.Stream{}, fmt.Errorf("get log stream: %w", err)
	}
	return stream, nil
}

// SoftDeleteStream marks the stream deleted and deactivates its keys in one
// transaction, so a deleted stream can never be opened.
func (s *Store) SoftDeleteStream(ctx context.Context, accountID, id uuid.UUID) error {
	tx, err := s.client.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin log stream deletion: %w", err)
	}
	defer tx.Rollback(ctx)

	result, err := tx.Exec(ctx,
		`UPDATE streams SET deleted_at = statement_timestamp()
		 WHERE id = $1 AND account_id = $2 AND deleted_at IS NULL`,
		id, accountID.String(),
	)
	if err != nil {
		return fmt.Errorf("soft delete log stream: %w", err)
	}
	if result.RowsAffected() != 1 {
		return logkeymanager.ErrStreamNotFound
	}
	if _, err := tx.Exec(ctx,
		`UPDATE api_keys
		 SET soft_deleted = TRUE,
		     deactivated_at = COALESCE(deactivated_at, statement_timestamp()),
		     deactivated_by = COALESCE(deactivated_by, $2)
		 WHERE stream_id = $1 AND soft_deleted = FALSE`,
		id, accountID.String(),
	); err != nil {
		return fmt.Errorf("deactivate log stream keys: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit log stream deletion: %w", err)
	}
	return nil
}
