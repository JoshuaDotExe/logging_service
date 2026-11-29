package logservice

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

type logHandlerStub struct {
	writeCalled bool
}

func (s *logHandlerStub) WriteLog(context.Context, Log) error {
	s.writeCalled = true
	return nil
}

func (*logHandlerStub) ReadLogsPaginated(context.Context, StreamRef, int, LogCursor) ([]Log, error) {
	return nil, nil
}

func (*logHandlerStub) ReadLogsAfter(context.Context, StreamRef, LogCursor, int) ([]Log, error) {
	return nil, nil
}

func (*logHandlerStub) StreamActive(context.Context, StreamRef) (bool, error) {
	return true, nil
}

func (*logHandlerStub) DeleteLog(context.Context, uuid.UUID, StreamRef) error {
	return nil
}

func (*logHandlerStub) DeleteLogsByStream(context.Context, StreamRef) error {
	return nil
}

func TestIngestRejectsMissingKeyID(t *testing.T) {
	logs := &logHandlerStub{}
	err := New(logs).Ingest(t.Context(), Identity{AccountID: uuid.NewString(), StreamID: uuid.New()}, "message")
	if err != ErrUnauthorized || logs.writeCalled {
		t.Fatalf("error = %v, write called = %v", err, logs.writeCalled)
	}
}

func TestIngestRejectsMissingStreamID(t *testing.T) {
	logs := &logHandlerStub{}
	err := New(logs).Ingest(t.Context(), Identity{AccountID: uuid.NewString(), KeyID: uuid.New()}, "message")
	if err != ErrUnauthorized || logs.writeCalled {
		t.Fatalf("error = %v, write called = %v", err, logs.writeCalled)
	}
}

func TestIngestRejectsNonUUIDAccountID(t *testing.T) {
	logs := &logHandlerStub{}
	service := New(logs)

	err := service.Ingest(context.Background(), Identity{AccountID: "account-123"}, "message")
	if err != ErrUnauthorized {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if logs.writeCalled {
		t.Fatal("log stored for an identity with an invalid account ID")
	}
}

func TestPaginatedEgressRejectsNonUUIDAccountID(t *testing.T) {
	service := New(&logHandlerStub{})

	_, _, err := service.PaginatedEgress(
		context.Background(),
		StreamRef{AccountID: "account-123", StreamID: uuid.New()},
		10,
		LogCursor{CreatedAt: time.Now()},
	)
	if err != ErrUnauthorized {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}
