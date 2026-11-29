package logkeymanager

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCreateStreamTrimsAndValidates(t *testing.T) {
	accountID := uuid.New()
	store := &storeStub{}
	stream, err := NewService(store).CreateStream(t.Context(), accountID, "  Production  ", "  edge servers ")
	if err != nil {
		t.Fatal(err)
	}
	if stream.Name != "Production" || stream.Description != "edge servers" ||
		stream.AccountID != accountID.String() || stream.ID == uuid.Nil || stream.CreatedAt.IsZero() {
		t.Fatalf("unexpected stream: %+v", stream)
	}

	for _, tt := range []struct {
		name        string
		accountID   uuid.UUID
		stream      string
		description string
		wantErr     error
	}{
		{"nil account", uuid.Nil, "x", "", ErrInvalidAccountID},
		{"blank name", accountID, "  ", "", ErrInvalidName},
		{"overlong name", accountID, strings.Repeat("é", 101), "", ErrInvalidName},
		{"overlong description", accountID, "x", strings.Repeat("d", 501), ErrInvalidDescription},
	} {
		store := &storeStub{}
		if _, err := NewService(store).CreateStream(t.Context(), tt.accountID, tt.stream, tt.description); !errors.Is(err, tt.wantErr) || store.calls != 0 {
			t.Fatalf("%s: error = %v, store calls = %d", tt.name, err, store.calls)
		}
	}
	if _, err := NewService(&storeStub{}).CreateStream(t.Context(), accountID, strings.Repeat("é", 100), ""); err != nil {
		t.Fatalf("100 multi-byte characters rejected: %v", err)
	}
}

func TestStreamOperationsScopeToTheAccount(t *testing.T) {
	accountID, streamID := uuid.New(), uuid.New()
	store := &storeStub{stream: Stream{ID: streamID}}
	service := NewService(store)

	streams, err := service.GetStreamsByAccountID(t.Context(), accountID)
	if err != nil || streams == nil || len(streams) != 0 || store.accountID != accountID {
		t.Fatalf("streams = %v, error = %v", streams, err)
	}
	if stream, err := service.GetStream(t.Context(), accountID, streamID); err != nil || stream.ID != streamID {
		t.Fatalf("stream = %+v, error = %v", stream, err)
	}
	if keys, err := service.GetLogKeysByStreamID(t.Context(), accountID, streamID); err != nil || keys == nil || store.id != streamID {
		t.Fatalf("keys = %v, error = %v", keys, err)
	}
	if err := service.DeleteStream(t.Context(), accountID, streamID); err != nil || store.accountID != accountID || store.id != streamID {
		t.Fatalf("delete error = %v", err)
	}
}

func TestStreamKeysRequireAnOwnedStream(t *testing.T) {
	store := &storeStub{err: ErrStreamNotFound}
	if _, err := NewService(store).GetLogKeysByStreamID(t.Context(), uuid.New(), uuid.New()); !errors.Is(err, ErrStreamNotFound) {
		t.Fatalf("error = %v, want ErrStreamNotFound", err)
	}
}

func TestStreamOperationsRejectNilIDs(t *testing.T) {
	store := &storeStub{}
	service := NewService(store)
	if _, err := service.GetStreamsByAccountID(t.Context(), uuid.Nil); !errors.Is(err, ErrInvalidAccountID) {
		t.Fatal(err)
	}
	if _, err := service.GetStream(t.Context(), uuid.New(), uuid.Nil); !errors.Is(err, ErrInvalidStreamID) {
		t.Fatal(err)
	}
	if err := service.DeleteStream(t.Context(), uuid.New(), uuid.Nil); !errors.Is(err, ErrInvalidStreamID) {
		t.Fatal(err)
	}
	if err := service.DeleteStream(t.Context(), uuid.Nil, uuid.New()); !errors.Is(err, ErrInvalidAccountID) {
		t.Fatal(err)
	}
	if _, err := service.GetLogKeysByStreamID(t.Context(), uuid.New(), uuid.Nil); !errors.Is(err, ErrInvalidStreamID) {
		t.Fatal(err)
	}
	if store.calls != 0 {
		t.Fatal("invalid IDs reached the store")
	}
}
