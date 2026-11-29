package postgresstore

import (
	"context"
	"errors"
	"fmt"

	"logging-service/internal/accountmanager"
	"logging-service/internal/authoriser"
	"logging-service/internal/logservice"
	"logging-service/internal/tokenhandler"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var _ logservice.LogHandler = (*Store)(nil)
var _ authoriser.APIKeyReader = (*Store)(nil)

type Store struct {
	client *pgxpool.Pool
}

func New(client *pgxpool.Pool) *Store {
	return &Store{client: client}
}

// StoreAPIKey inserts a key only while its stream is active and owned by the
// key's account; otherwise it returns pgx.ErrNoRows. The stream row is locked
// so a concurrent stream deletion cannot leave an active key behind.
func (s *Store) StoreAPIKey(ctx context.Context, entry *APIKeyEntry) error {
	scopes := entry.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	err := s.client.QueryRow(
		ctx,
		`INSERT INTO api_keys (account_id, stream_id, name, key, created_at, exp, rate_limit_window, rate_limit_max, scopes)
		 SELECT $1, id, $3, $4, $5, $6, $7, $8, $9
		 FROM streams
		 WHERE id = $2 AND account_id = $1 AND deleted_at IS NULL
		 FOR SHARE
		 RETURNING id`,
		entry.AccountID,
		entry.StreamID,
		entry.Name,
		entry.Key,
		entry.CreatedAt,
		entry.Exp,
		entry.RateLimitWindow,
		entry.RateLimitMax,
		scopes,
	).Scan(&entry.ID)
	if err != nil {
		return fmt.Errorf("store API key: %w", err)
	}
	return nil
}

func (s *Store) WriteLog(ctx context.Context, entry logservice.Log) error {
	return s.StoreLog(ctx, &LogEntry{
		ID:        entry.ID,
		AccountID: entry.AccountID,
		KeyID:     entry.KeyID,
		StreamID:  entry.StreamID,
		Log:       entry.Log,
		CreatedAt: entry.CreatedAt,
	})
}

func (s *Store) ReadLogsPaginated(
	ctx context.Context,
	stream logservice.StreamRef,
	limit int,
	cursor logservice.LogCursor,
) ([]logservice.Log, error) {
	entries, err, _ := s.GetPaginatedLogsByStream(ctx, stream, limit, cursor)
	if err != nil {
		return nil, err
	}
	return toServiceLogs(entries), nil
}

// ReadLogsAfter returns up to limit logs strictly after the cursor, oldest
// first.
func (s *Store) ReadLogsAfter(
	ctx context.Context,
	stream logservice.StreamRef,
	after logservice.LogCursor,
	limit int,
) ([]logservice.Log, error) {
	rows, err := s.client.Query(
		ctx,
		`SELECT id, account_id, api_key_id, stream_id, log, created_at
		 FROM logs
		 WHERE account_id = $1 AND stream_id = $2 AND (created_at, id) > ($3, $4)
		 ORDER BY created_at ASC, id ASC
		 LIMIT $5`,
		stream.AccountID, stream.StreamID, after.CreatedAt, after.ID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query stream logs after cursor: %w", err)
	}
	defer rows.Close()
	logs, err := scanLogEntries(rows)
	if err != nil {
		return nil, err
	}
	return toServiceLogs(logs), nil
}

func (s *Store) StreamActive(ctx context.Context, stream logservice.StreamRef) (bool, error) {
	var active bool
	err := s.client.QueryRow(
		ctx,
		`SELECT EXISTS (
		     SELECT 1 FROM streams
		     WHERE id = $1 AND account_id = $2 AND deleted_at IS NULL
		 )`,
		stream.StreamID, stream.AccountID,
	).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("check stream: %w", err)
	}
	return active, nil
}

func toServiceLogs(entries []*LogEntry) []logservice.Log {
	logs := make([]logservice.Log, 0, len(entries))
	for _, entry := range entries {
		logs = append(logs, logservice.Log{
			ID:        entry.ID,
			AccountID: entry.AccountID,
			KeyID:     entry.KeyID,
			StreamID:  entry.StreamID,
			Log:       entry.Log,
			CreatedAt: entry.CreatedAt,
		})
	}
	return logs
}

func scanLogEntries(rows pgx.Rows) ([]*LogEntry, error) {
	var logs []*LogEntry
	for rows.Next() {
		var log LogEntry
		if err := rows.Scan(&log.ID, &log.AccountID, &log.KeyID, &log.StreamID, &log.Log, &log.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan stream log: %w", err)
		}
		logs = append(logs, &log)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stream logs: %w", err)
	}
	return logs, nil
}

// StoreLog inserts the log and notifies followers of its stream. The
// notification is delivered when the insert commits.
func (s *Store) StoreLog(ctx context.Context, entry *LogEntry) error {
	_, err := s.client.Exec(
		ctx,
		`WITH inserted AS (
		     INSERT INTO logs (id, account_id, api_key_id, stream_id, log, created_at)
		     VALUES ($1, $2, $3, $4, $5, $6)
		     RETURNING stream_id
		 )
		 SELECT pg_notify('`+logStreamChannel+`', stream_id::text) FROM inserted`,
		entry.ID,
		entry.AccountID,
		entry.KeyID,
		entry.StreamID,
		entry.Log,
		entry.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("store log: %w", err)
	}
	return nil
}

func (s *Store) GetLogsByAccount(ctx context.Context, accountID string) ([]*LogEntry, error) {
	rows, err := s.client.Query(
		ctx,
		`SELECT id, account_id, log, created_at
		 FROM logs
		 WHERE account_id = $1
		 ORDER BY created_at DESC`,
		accountID,
	)
	if err != nil {
		return nil, fmt.Errorf("query account logs: %w", err)
	}
	defer rows.Close()

	var logs []*LogEntry
	for rows.Next() {
		var log LogEntry
		if err := rows.Scan(&log.ID, &log.AccountID, &log.Log, &log.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan account log: %w", err)
		}
		logs = append(logs, &log)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate account logs: %w", err)
	}
	return logs, nil
}

func (s *Store) GetPaginatedLogsByStream(
	ctx context.Context,
	stream logservice.StreamRef,
	limit int,
	cursor logservice.LogCursor,
) ([]*LogEntry, error, bool) {
	query := `
		SELECT id, account_id, api_key_id, stream_id, log, created_at
		FROM logs
		WHERE account_id = $1 AND stream_id = $2`
	args := []any{stream.AccountID, stream.StreamID}
	if !cursor.CreatedAt.IsZero() {
		query += ` AND (created_at, id) < ($3, $4)`
		args = append(args, cursor.CreatedAt, cursor.ID)
	}
	query += `
		ORDER BY created_at DESC, id DESC
		LIMIT $` + fmt.Sprint(len(args)+1)
	args = append(args, limit+1)

	rows, err := s.client.Query(
		ctx,
		query,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("query stream logs: %w", err), false
	}
	defer rows.Close()

	logs, err := scanLogEntries(rows)
	if err != nil {
		return nil, err, false
	}
	return logs, nil, len(logs) > limit
}

func (s *Store) GetAPIKeyByAPIKeyHash(ctx context.Context, apiKeyHash string) (*APIKeyEntry, error) {
	row := s.client.QueryRow(
		ctx,
		`SELECT k.id, k.account_id, k.stream_id, k.name, k.key, k.created_at, k.exp,
		        k.rate_limit_window, k.rate_limit_max,
		        k.deactivated_at, k.deactivated_by, k.soft_deleted, k.scopes
		 FROM api_keys k
		 JOIN streams s ON s.id = k.stream_id AND s.account_id = k.account_id
		 WHERE k.key = $1
		   AND k.soft_deleted = FALSE
		   AND k.deactivated_at IS NULL
		   AND k.exp > EXTRACT(EPOCH FROM statement_timestamp())
		   AND s.deleted_at IS NULL`,
		apiKeyHash,
	)
	var entry APIKeyEntry
	if err := row.Scan(
		&entry.ID, &entry.AccountID, &entry.StreamID, &entry.Name, &entry.Key, &entry.CreatedAt, &entry.Exp,
		&entry.RateLimitWindow, &entry.RateLimitMax,
		&entry.DeactivatedAt, &entry.DeactivatedBy, &entry.SoftDeleted,
		&entry.Scopes,
	); err != nil {
		return nil, fmt.Errorf("get active API key: %w", err)
	}
	return &entry, nil
}

func (s *Store) GetAPIKeyCredentials(ctx context.Context, keyHash string) (authoriser.Credentials, error) {
	entry, err := s.GetAPIKeyByAPIKeyHash(ctx, keyHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return authoriser.Credentials{}, authoriser.ErrInvalidAPIKey
	}
	if err != nil {
		return authoriser.Credentials{}, err
	}
	return authoriser.Credentials{
		AccountID: entry.AccountID, KeyID: entry.ID, StreamID: entry.StreamID, Scopes: entry.Scopes,
	}, nil
}

func (s *Store) SoftDeleteAPIKeyByAPIKeyHash(ctx context.Context, apiKeyHash string) error {
	return s.deactivateAPIKey(ctx, `UPDATE api_keys
		 SET soft_deleted = TRUE,
		     deactivated_at = COALESCE(deactivated_at, statement_timestamp())
		 WHERE key = $1`, apiKeyHash)
}

func (s *Store) deactivateAPIKey(ctx context.Context, query string, value any) error {
	result, err := s.client.Exec(
		ctx,
		query,
		value,
	)
	if err != nil {
		return fmt.Errorf("deactivate API key: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("deactivate API key: %w", pgx.ErrNoRows)
	}
	return nil
}

func (s *Store) DeleteLogsByStream(ctx context.Context, stream logservice.StreamRef) error {
	result, err := s.client.Exec(
		ctx,
		`DELETE FROM logs
		 WHERE account_id = $1 AND stream_id = $2`,
		stream.AccountID,
		stream.StreamID,
	)
	if err != nil {
		return fmt.Errorf("delete logs by stream: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("delete logs by stream: %w", pgx.ErrNoRows)
	}
	return nil
}

func (s *Store) DeleteLog(ctx context.Context, logID uuid.UUID, stream logservice.StreamRef) error {
	result, err := s.client.Exec(
		ctx,
		`DELETE FROM logs
		 WHERE id = $1
		   AND account_id = $2 AND stream_id = $3`,
		logID,
		stream.AccountID,
		stream.StreamID,
	)
	if err != nil {
		return fmt.Errorf("delete log: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("delete log: %w", pgx.ErrNoRows)
	}
	return nil
}

func (s *Store) CreateAccount(ctx context.Context, account accountmanager.AccountEntry) error {
	_, err := s.client.Exec(
		ctx,
		`INSERT INTO accounts (id, username, email, password_hash, password_changed_at, role, status, email_verified_at, mfa_secret_encrypted, mfa_enabled_at, failed_login_count, locked_until, last_login_at, created_at, updated_at, deleted_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		account.ID, account.Username, account.Email, account.PasswordHash, account.PasswordChangedAt,
		account.Role, account.Status, account.EmailVerifiedAt, account.MFASecretEncrypted, account.MFAEnabledAt,
		account.FailedLoginCount, account.LockedUntil, account.LastLoginAt, account.CreatedAt, account.UpdatedAt, account.DeletedAt,
	)
	if err != nil {
		return fmt.Errorf("create account: %w", err)
	}
	return nil
}

func (s *Store) GetAccountDetails(ctx context.Context, username string) (*accountmanager.AccountDetails, error) {
	row := s.client.QueryRow(
		ctx,
		`SELECT id, username, email, email_verified_at IS NOT NULL, status, role,
		        mfa_enabled_at IS NOT NULL, created_at, updated_at, last_login_at
		 FROM accounts
		 WHERE username = $1`,
		username,
	)
	var details accountmanager.AccountDetails
	if err := row.Scan(
		&details.ID, &details.Username, &details.Email, &details.EmailVerified, &details.Status, &details.Role, &details.MFAEnabled, &details.CreatedAt, &details.UpdatedAt, &details.LastLoginAt,
	); err != nil {
		return nil, fmt.Errorf("get account details: %w", err)
	}
	return &details, nil
}

func (s *Store) DeleteAccount(ctx context.Context, id uuid.UUID) error {
	result, err := s.client.Exec(
		ctx,
		`DELETE FROM accounts
		 WHERE id = $1`,
		id,
	)
	if err != nil {
		return fmt.Errorf("delete account: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("delete account: %w", pgx.ErrNoRows)
	}
	return nil
}

func (s *Store) SoftDeleteAccount(ctx context.Context, id uuid.UUID) error {
	result, err := s.client.Exec(
		ctx,
		`UPDATE accounts
		 SET deleted_at = NOW()
		 WHERE id = $1`,
		id,
	)
	if err != nil {
		return fmt.Errorf("soft delete account: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("soft delete account: %w", pgx.ErrNoRows)
	}
	return nil
}

func (s *Store) SoftDeleteAccountByID(ctx context.Context, id uuid.UUID) error {
	tx, err := s.client.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin account deletion: %w", err)
	}
	defer tx.Rollback(ctx)

	result, err := tx.Exec(ctx, `
        UPDATE accounts
        SET deleted_at = now(),
            updated_at = now()
        WHERE id = $1
          AND deleted_at IS NULL
    `, id)
	if err != nil {
		return fmt.Errorf("soft delete account: %w", err)
	}
	if result.RowsAffected() != 1 {
		return tokenhandler.ErrAccountIneligible
	}

	_, err = tx.Exec(ctx, `
        UPDATE streams
        SET deleted_at = now()
        WHERE account_id = $1
          AND deleted_at IS NULL
    `, id.String())
	if err != nil {
		return fmt.Errorf("soft delete account streams: %w", err)
	}

	_, err = tx.Exec(ctx, `
        UPDATE api_keys
        SET soft_deleted = true,
            deactivated_at = COALESCE(deactivated_at, now()),
            deactivated_by = $2
        WHERE account_id = $1
          AND soft_deleted = false
    `, id.String(), id.String())
	if err != nil {
		return fmt.Errorf("soft delete account API keys: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit account deletion: %w", err)
	}
	return nil
}
