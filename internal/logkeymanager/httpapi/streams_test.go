package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"logging-service/internal/logkeymanager"

	"github.com/google/uuid"
)

func TestCreateStreamEndpoint(t *testing.T) {
	for _, tt := range []struct {
		name       string
		body       string
		wantStatus int
	}{
		{name: "name and description", body: `{"name":" Production ","description":"Edge servers"}`, wantStatus: http.StatusCreated},
		{name: "name only", body: `{"name":"Staging"}`, wantStatus: http.StatusCreated},
		{name: "account in body is ignored", body: fmt.Sprintf(`{"name":"Staging","account_id":%q}`, uuid.NewString()), wantStatus: http.StatusCreated},
		{name: "missing name", body: `{}`, wantStatus: http.StatusBadRequest},
		{name: "blank name", body: `{"name":"   "}`, wantStatus: http.StatusBadRequest},
		{name: "overlong name", body: `{"name":"` + strings.Repeat("n", 101) + `"}`, wantStatus: http.StatusBadRequest},
		{name: "overlong description", body: `{"name":"x","description":"` + strings.Repeat("d", 501) + `"}`, wantStatus: http.StatusBadRequest},
		{name: "malformed", body: `{`, wantStatus: http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &storeStub{}
			response := serveRequest(testRouter(store, testManagementKey), http.MethodPost, "/stream", tt.body, testManagementKey)
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if tt.wantStatus != http.StatusCreated {
				if store.calls != 0 {
					t.Fatal("invalid input reached the store")
				}
				return
			}
			if store.stream.AccountID != testAccountID {
				t.Fatalf("stream created for account %q, want the authenticated account", store.stream.AccountID)
			}
			var body map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"id", "name", "description", "created_at"} {
				if _, ok := body[field]; !ok {
					t.Fatalf("response lacks %q: %s", field, response.Body.String())
				}
			}
			if _, ok := body["account_id"]; ok {
				t.Fatalf("response exposes the account ID: %s", response.Body.String())
			}
			if body["name"] != strings.TrimSpace(store.stream.Name) || store.stream.Name != strings.TrimSpace(store.stream.Name) {
				t.Fatalf("name was not trimmed: %q", store.stream.Name)
			}
		})
	}
}

func TestStreamEndpointsUseTheAuthenticatedAccount(t *testing.T) {
	streamID := uuid.New()
	account := uuid.MustParse(testAccountID)
	created := time.Now().UTC().Truncate(time.Second)
	stream := logkeymanager.Stream{ID: streamID, AccountID: testAccountID, Name: "Production", CreatedAt: created}
	key := logkeymanager.LogKey{
		ID: uuid.New(), AccountID: testAccountID, StreamID: streamID, Name: "ci",
		Scopes: []string{"write"}, CreatedAt: created, ExpiresAt: created.Add(time.Hour),
	}
	for _, tt := range []struct {
		name   string
		method string
		path   string
		want   int
		check  func(*testing.T, *storeStub, string)
	}{
		{"list", http.MethodGet, "/stream", http.StatusOK, func(t *testing.T, s *storeStub, body string) {
			if s.accountID != account || !strings.Contains(body, `"streams":[`) || strings.Contains(body, "account_id") {
				t.Fatalf("account = %s, body = %s", s.accountID, body)
			}
		}},
		{"get", http.MethodGet, "/stream/" + streamID.String(), http.StatusOK, func(t *testing.T, s *storeStub, _ string) {
			if s.accountID != account || s.id != streamID {
				t.Fatalf("store saw account %s, stream %s", s.accountID, s.id)
			}
		}},
		{"keys", http.MethodGet, "/stream/" + streamID.String() + "/keys", http.StatusOK, func(t *testing.T, s *storeStub, body string) {
			if s.accountID != account || s.id != streamID {
				t.Fatalf("store saw account %s, stream %s", s.accountID, s.id)
			}
			if strings.Contains(body, `"api_key"`) || strings.Contains(body, "key_hash") ||
				!strings.Contains(body, `"stream_id"`) || !strings.Contains(body, `"name":"ci"`) ||
				!strings.Contains(body, `"expires_at"`) || !strings.Contains(body, `"scopes":["write"]`) {
				t.Fatalf("unexpected key metadata: %s", body)
			}
		}},
		{"delete", http.MethodDelete, "/stream/" + streamID.String(), http.StatusNoContent, func(t *testing.T, s *storeStub, _ string) {
			if s.accountID != account || s.id != streamID {
				t.Fatalf("store saw account %s, stream %s", s.accountID, s.id)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &storeStub{stream: stream, streams: []logkeymanager.Stream{stream}, keys: []logkeymanager.LogKey{key}}
			response := serveRequest(testRouter(store, testManagementKey), tt.method, tt.path, "", testManagementKey)
			if response.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.want, response.Body.String())
			}
			tt.check(t, store, response.Body.String())
		})
	}
}

func TestStreamEndpointsHideOtherAccountsStreams(t *testing.T) {
	for _, tt := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/stream/" + uuid.NewString()},
		{http.MethodGet, "/stream/" + uuid.NewString() + "/keys"},
		{http.MethodDelete, "/stream/" + uuid.NewString()},
	} {
		store := &storeStub{err: logkeymanager.ErrStreamNotFound}
		response := serveRequest(testRouter(store, testManagementKey), tt.method, tt.path, "", testManagementKey)
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404: %s", tt.method, tt.path, response.Code, response.Body.String())
		}
	}
}

func TestStreamEndpointsRejectBadIDsAndMissingAuth(t *testing.T) {
	for _, tt := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/stream/invalid"},
		{http.MethodGet, "/stream/invalid/keys"},
		{http.MethodDelete, "/stream/" + uuid.Nil.String()},
	} {
		store := &storeStub{}
		response := serveRequest(testRouter(store, testManagementKey), tt.method, tt.path, "", testManagementKey)
		if response.Code != http.StatusBadRequest || store.calls != 0 {
			t.Fatalf("%s %s status = %d, store calls = %d", tt.method, tt.path, response.Code, store.calls)
		}
	}
	for _, tt := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/stream"},
		{http.MethodGet, "/stream"},
		{http.MethodGet, "/stream/" + uuid.NewString()},
		{http.MethodGet, "/stream/" + uuid.NewString() + "/keys"},
		{http.MethodDelete, "/stream/" + uuid.NewString()},
	} {
		store := &storeStub{}
		response := serveRequest(testRouter(store, testManagementKey), tt.method, tt.path, `{"name":"x"}`, "wrong")
		if response.Code != http.StatusUnauthorized || store.calls != 0 {
			t.Fatalf("%s %s status = %d, store calls = %d", tt.method, tt.path, response.Code, store.calls)
		}
	}
}
