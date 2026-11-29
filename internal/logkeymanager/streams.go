package logkeymanager

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Stream is the metadata of a log stream: the door that API keys open.
type Stream struct {
	ID          uuid.UUID `json:"id"`
	AccountID   string    `json:"-"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Service) CreateStream(ctx context.Context, accountID uuid.UUID, name, description string) (Stream, error) {
	if accountID == uuid.Nil {
		return Stream{}, ErrInvalidAccountID
	}
	name, description = strings.TrimSpace(name), strings.TrimSpace(description)
	if name == "" || utf8.RuneCountInString(name) > maxNameLength {
		return Stream{}, ErrInvalidName
	}
	if utf8.RuneCountInString(description) > maxDescriptionLength {
		return Stream{}, ErrInvalidDescription
	}
	stream, err := s.store.CreateStream(ctx, Stream{
		AccountID:   accountID.String(),
		Name:        name,
		Description: description,
		CreatedAt:   time.Now().UTC().Truncate(time.Second),
	})
	if err != nil {
		return Stream{}, fmt.Errorf("create log stream: %w", err)
	}
	return stream, nil
}

func (s *Service) GetStreamsByAccountID(ctx context.Context, accountID uuid.UUID) ([]Stream, error) {
	if accountID == uuid.Nil {
		return nil, ErrInvalidAccountID
	}
	streams, err := s.store.GetStreamsByAccountID(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("get account log streams: %w", err)
	}
	if streams == nil {
		streams = []Stream{}
	}
	return streams, nil
}

// GetStream returns a stream only if it is active and owned by the account.
func (s *Service) GetStream(ctx context.Context, accountID, id uuid.UUID) (Stream, error) {
	if accountID == uuid.Nil {
		return Stream{}, ErrInvalidAccountID
	}
	if id == uuid.Nil {
		return Stream{}, ErrInvalidStreamID
	}
	stream, err := s.store.GetStream(ctx, accountID, id)
	if err != nil {
		return Stream{}, fmt.Errorf("get log stream: %w", err)
	}
	return stream, nil
}

// DeleteStream soft-deletes the stream and deactivates every key that opens
// it. Logs are kept.
func (s *Service) DeleteStream(ctx context.Context, accountID, id uuid.UUID) error {
	if accountID == uuid.Nil {
		return ErrInvalidAccountID
	}
	if id == uuid.Nil {
		return ErrInvalidStreamID
	}
	if err := s.store.SoftDeleteStream(ctx, accountID, id); err != nil {
		return fmt.Errorf("soft delete log stream: %w", err)
	}
	return nil
}
