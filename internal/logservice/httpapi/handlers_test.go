package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"logging-service/internal/logservice"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type deletionStoreStub struct {
	deletedStream logservice.StreamRef
	called        bool
	err           error
	logs          []logservice.Log
}

func (*deletionStoreStub) WriteLog(context.Context, logservice.Log) error {
	return nil
}

func (s *deletionStoreStub) ReadLogsPaginated(context.Context, logservice.StreamRef, int, logservice.LogCursor) ([]logservice.Log, error) {
	return s.logs, nil
}

func (s *deletionStoreStub) ReadLogsAfter(context.Context, logservice.StreamRef, logservice.LogCursor, int) ([]logservice.Log, error) {
	return nil, nil
}

func (*deletionStoreStub) StreamActive(context.Context, logservice.StreamRef) (bool, error) {
	return true, nil
}

func (*deletionStoreStub) DeleteLog(context.Context, uuid.UUID, logservice.StreamRef) error {
	return nil
}

func (s *deletionStoreStub) DeleteLogsByStream(_ context.Context, stream logservice.StreamRef) error {
	s.called = true
	s.deletedStream = stream
	return s.err
}

func TestGetLogsOmitsAccountID(t *testing.T) {
	accountID := uuid.NewString()
	keyID := uuid.New()
	streamID := uuid.New()
	now := time.Now().UTC()
	tests := []struct {
		name  string
		logs  []logservice.Log
		query string
	}{
		{
			name: "single page",
			logs: []logservice.Log{{
				ID:        uuid.New(),
				AccountID: accountID,
				Log:       "first",
				CreatedAt: now,
			}},
		},
		{
			name:  "paginated",
			query: "?limit=1",
			logs: []logservice.Log{
				{ID: uuid.New(), AccountID: accountID, Log: "first", CreatedAt: now},
				{ID: uuid.New(), AccountID: accountID, Log: "second", CreatedAt: now.Add(time.Second)},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &deletionStoreStub{logs: tt.logs}
			handlers := &Handlers{
				service: logservice.New(store),
				logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			}
			router := gin.New()
			router.GET("/logs", func(c *gin.Context) {
				c.Set(identityContextKey, logservice.Identity{AccountID: accountID, KeyID: keyID, StreamID: streamID})
				c.Next()
			}, handlers.getLogs)

			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/logs"+tt.query, nil))

			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
			}
			var body struct {
				Logs []map[string]json.RawMessage `json:"logs"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(body.Logs) == 0 {
				t.Fatal("response contains no logs")
			}
			for _, log := range body.Logs {
				if _, exists := log["account_id"]; exists {
					t.Errorf("response log contains account_id: %s", response.Body.String())
				}
			}
		})
	}
}

func TestDeleteLogsByStream(t *testing.T) {
	accountID := uuid.New()
	keyID := uuid.New()
	streamID := uuid.New()
	identity := logservice.Identity{AccountID: accountID.String(), KeyID: keyID, StreamID: streamID}
	for _, tt := range []struct {
		name        string
		identity    interface{}
		query       string
		storeErr    error
		wantStatus  int
		wantAccount uuid.UUID
		wantCalled  bool
	}{
		{
			name:       "authenticated stream without query",
			identity:   identity,
			wantStatus: http.StatusNoContent, wantAccount: accountID, wantCalled: true,
		},
		{
			name:       "query cannot override authenticated account",
			identity:   identity,
			query:      "?account_id=" + uuid.NewString() + "&stream_id=" + uuid.NewString(),
			wantStatus: http.StatusNoContent, wantAccount: accountID, wantCalled: true,
		},
		{
			name:       "missing identity",
			wantStatus: http.StatusInternalServerError,
		},
		{
			name: "invalid identity type", identity: "not-an-identity",
			wantStatus: http.StatusInternalServerError,
		},
		{
			name: "identity without stream", identity: logservice.Identity{AccountID: accountID.String(), KeyID: keyID},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "store error", identity: identity,
			storeErr:   errors.New("delete failed"),
			wantStatus: http.StatusInternalServerError, wantAccount: accountID, wantCalled: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &deletionStoreStub{err: tt.storeErr}
			handlers := &Handlers{
				service: logservice.New(store),
				logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			}
			router := gin.New()
			router.DELETE("/logs", func(c *gin.Context) {
				if tt.identity != nil {
					c.Set(identityContextKey, tt.identity)
				}
				c.Next()
			}, handlers.deleteLogsByStream)

			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/logs"+tt.query, nil))

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if store.called != tt.wantCalled || (tt.wantCalled && (store.deletedStream.AccountID != tt.wantAccount.String() || store.deletedStream.StreamID != streamID)) {
				t.Fatalf("delete called = %v, stream = %+v; want %v, account %q, stream %q",
					store.called, store.deletedStream, tt.wantCalled, tt.wantAccount, streamID)
			}
		})
	}
}
