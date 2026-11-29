package logservice

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	ErrUnauthorized   = errors.New("unauthorized")
	ErrInvalidLog     = errors.New("invalid log")
	ErrInvalidCursor  = errors.New("invalid cursor")
	ErrStreamNotFound = errors.New("stream not found")
)

// Identity is what an API key resolves to: the key, and the stream (door)
// it opens.
type Identity struct {
	AccountID string
	KeyID     uuid.UUID
	StreamID  uuid.UUID
	KeyHash   string
}

// StreamRef names a stream within its owning account. Both API keys and
// logged-in accounts reach logs through one.
type StreamRef struct {
	AccountID string
	StreamID  uuid.UUID
}

func (i Identity) Stream() StreamRef {
	return StreamRef{AccountID: i.AccountID, StreamID: i.StreamID}
}

type Log struct {
	ID        uuid.UUID `json:"id"`
	AccountID string    `json:"-"`
	KeyID     uuid.UUID `json:"key_id"`
	StreamID  uuid.UUID `json:"-"`
	Log       string    `json:"log"`
	CreatedAt time.Time `json:"created_at"`
}

type LogCursor struct {
	ID        uuid.UUID
	CreatedAt time.Time
}

type LogHandler interface {
	WriteLog(ctx context.Context, entry Log) error
	ReadLogsPaginated(ctx context.Context, stream StreamRef, limit int, cursor LogCursor) ([]Log, error)
	ReadLogsAfter(ctx context.Context, stream StreamRef, after LogCursor, limit int) ([]Log, error)
	StreamActive(ctx context.Context, stream StreamRef) (bool, error)
	DeleteLog(ctx context.Context, logID uuid.UUID, stream StreamRef) error
	DeleteLogsByStream(ctx context.Context, stream StreamRef) error
}

type Service struct {
	logs     LogHandler
	notifier Notifier
}

type Option func(*Service)

// WithNotifier lets live followers wake as soon as a log is written instead
// of waiting for the next poll.
func WithNotifier(notifier Notifier) Option {
	return func(s *Service) { s.notifier = notifier }
}

func New(logs LogHandler, options ...Option) *Service {
	service := &Service{logs: logs}
	for _, option := range options {
		option(service)
	}
	return service
}

func (s *Service) Ingest(
	ctx context.Context,
	identity Identity,
	log string,
) error {
	if !validIdentity(identity) {
		return ErrUnauthorized
	}
	if log == "" {
		return ErrInvalidLog
	}

	err := s.logs.WriteLog(ctx, Log{
		AccountID: identity.AccountID,
		KeyID:     identity.KeyID,
		StreamID:  identity.StreamID,
		ID:        uuid.New(),
		Log:       log,
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("store log: %w", err)
	}
	return nil
}

// AccountStream resolves a stream for a logged-in account. Streams that do
// not exist, belong to another account or are deleted are all reported as
// not found so account IDs cannot be probed.
func (s *Service) AccountStream(
	ctx context.Context,
	accountID uuid.UUID,
	streamID uuid.UUID,
) (StreamRef, error) {
	stream := StreamRef{AccountID: accountID.String(), StreamID: streamID}
	if !validStream(stream) {
		return StreamRef{}, ErrStreamNotFound
	}
	active, err := s.logs.StreamActive(ctx, stream)
	if err != nil {
		return StreamRef{}, fmt.Errorf("check stream: %w", err)
	}
	if !active {
		return StreamRef{}, ErrStreamNotFound
	}
	return stream, nil
}

func (s *Service) PaginatedEgress(
	ctx context.Context,
	stream StreamRef,
	limit int,
	cursor LogCursor,
) ([]Log, bool, error) {
	if !validStream(stream) {
		return nil, false, ErrUnauthorized
	}
	hasCursorID := cursor.ID != uuid.Nil
	hasCursorTime := !cursor.CreatedAt.IsZero()
	if hasCursorID != hasCursorTime {
		return nil, false, ErrInvalidCursor
	}

	logs, err := s.logs.ReadLogsPaginated(ctx, stream, limit, cursor)
	if err != nil {
		return nil, false, fmt.Errorf("retrieve logs: %w", err)
	}
	next := false
	if len(logs) > limit {
		next = true
		logs = logs[:limit]
	}
	return logs, next, nil
}

func (s *Service) DeleteLogsByStream(
	ctx context.Context,
	identity Identity,
) error {
	if !validIdentity(identity) {
		return ErrUnauthorized
	}
	err := s.logs.DeleteLogsByStream(ctx, identity.Stream())
	if err != nil {
		return fmt.Errorf("delete logs by stream: %w", err)
	}
	return nil
}

func validStream(stream StreamRef) bool {
	accountID, err := uuid.Parse(stream.AccountID)
	return err == nil && accountID != uuid.Nil && stream.StreamID != uuid.Nil
}

func validIdentity(identity Identity) bool {
	return validStream(identity.Stream()) && identity.KeyID != uuid.Nil
}

func (s *Service) DeleteLog(
	ctx context.Context,
	logID uuid.UUID,
	identity Identity,
) error {
	if logID == uuid.Nil {
		return ErrInvalidLog
	}
	if !validIdentity(identity) {
		return ErrUnauthorized
	}
	err := s.logs.DeleteLog(ctx, logID, identity.Stream())
	if err != nil {
		return fmt.Errorf("delete log: %w", err)
	}
	return nil
}
