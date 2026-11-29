package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"logging-service/internal/authoriser"
	"logging-service/internal/logservice"
	"logging-service/internal/tokenhandler"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	followInterval         = 10 * time.Second // below the proxy's 15s read timeout
	followWriteTimeout     = 10 * time.Second
	maxFollowersPerAccount = 10
)

var errAccessRevoked = errors.New("access revoked")

// followerLimiter caps concurrent live streams per account.
type followerLimiter struct {
	mu     sync.Mutex
	max    int
	counts map[string]int
}

func newFollowerLimiter(max int) *followerLimiter {
	return &followerLimiter{max: max, counts: map[string]int{}}
}

func (l *followerLimiter) acquire(accountID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts[accountID] >= l.max {
		return false
	}
	l.counts[accountID]++
	return true
}

func (l *followerLimiter) release(accountID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts[accountID]--; l.counts[accountID] <= 0 {
		delete(l.counts, accountID)
	}
}

// followLogs streams the logs of the stream an API key opens. The key must
// hold the read scope and is rechecked while the stream is open.
func (h *Handlers) followLogs(c *gin.Context) {
	value, exists := c.Get(identityContextKey)
	identity, valid := value.(logservice.Identity)
	if !exists || !valid {
		h.logger.Error("missing live logs identity")
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	apiKey := c.GetHeader("X-API-Key")
	h.serveFollow(c, identity.Stream(), time.Time{}, func(ctx context.Context) error {
		decision, err := h.authorizer.Authorize(ctx, apiKey, authoriser.ScopeRead)
		if err != nil {
			return err
		}
		if !decision.Authorized || decision.KeyID != identity.KeyID || decision.StreamID != identity.StreamID {
			return errAccessRevoked
		}
		return nil
	})
}

// followStreamLogs streams a stream's logs to the logged-in account that owns
// it. The stream ends when the access token expires.
func (h *Handlers) followStreamLogs(c *gin.Context) {
	stream, ok := h.accountStream(c)
	if !ok {
		return
	}
	accountID := tokenhandler.CurrentAccount(c).ID
	expiry, _ := tokenhandler.CurrentTokenExpiry(c)
	h.serveFollow(c, stream, expiry, func(ctx context.Context) error {
		if _, err := h.accounts.GetActiveAccount(ctx, accountID); err != nil {
			return err
		}
		_, err := h.service.AccountStream(ctx, accountID, stream.StreamID)
		return err
	})
}

// serveFollow writes the stream as server-sent events. Each log is an event
// whose id is a cursor; a client that reconnects with it in Last-Event-ID
// resumes after that log.
func (h *Handlers) serveFollow(
	c *gin.Context,
	stream logservice.StreamRef,
	expiry time.Time,
	revalidate func(context.Context) error,
) {
	after, err := parseEventCursor(c.GetHeader("Last-Event-ID"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid Last-Event-ID"})
		return
	}
	if !h.followers.acquire(stream.AccountID) {
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "too many live streams"})
		return
	}
	defer h.followers.release(stream.AccountID)

	ctx := c.Request.Context()
	if !expiry.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, expiry)
		defer cancel()
	}

	// The server-wide timeouts are meant for short requests; a read deadline
	// would cancel the request context of a stream that is still open.
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetReadDeadline(time.Time{})
	write := func(data []byte) error {
		_ = controller.SetWriteDeadline(time.Now().Add(followWriteTimeout))
		if _, err := c.Writer.Write(data); err != nil {
			return err
		}
		return controller.Flush()
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	if err := write([]byte(": connected\n\n")); err != nil {
		return
	}

	err = h.service.Follow(ctx, stream, after, logservice.FollowOptions{
		Interval:   h.interval,
		Revalidate: revalidate,
		Heartbeat:  func() error { return write([]byte(": keep-alive\n\n")) },
	}, func(logs []logservice.Log) error {
		var events bytes.Buffer
		for _, entry := range logs {
			payload, err := json.Marshal(entry)
			if err != nil {
				return err
			}
			fmt.Fprintf(&events, "id: %s\nevent: log\ndata: %s\n\n", eventCursor(entry), payload)
		}
		return write(events.Bytes())
	})

	reason := "error"
	switch {
	case c.Request.Context().Err() != nil:
		return // the client left or the server is shutting down
	case !expiry.IsZero() && !time.Now().Before(expiry):
		reason = "token_expired"
	case errors.Is(err, errAccessRevoked), errors.Is(err, logservice.ErrStreamNotFound),
		errors.Is(err, tokenhandler.ErrAccountIneligible):
		reason = "access_revoked"
	default:
		h.logger.Error("live log stream failed", "error", err)
	}
	_ = write([]byte(fmt.Sprintf("event: close\ndata: {\"reason\":%q}\n\n", reason)))
}

func eventCursor(entry logservice.Log) string {
	return entry.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + entry.ID.String()
}

// parseEventCursor reads a Last-Event-ID. Without one, the stream starts at
// the current time.
func parseEventCursor(value string) (logservice.LogCursor, error) {
	if value == "" {
		return logservice.LogCursor{CreatedAt: time.Now().UTC()}, nil
	}
	timestamp, id, found := strings.Cut(value, "|")
	if !found {
		return logservice.LogCursor{}, errors.New("malformed cursor")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return logservice.LogCursor{}, err
	}
	logID, err := uuid.Parse(id)
	if err != nil {
		return logservice.LogCursor{}, err
	}
	return logservice.LogCursor{ID: logID, CreatedAt: createdAt}, nil
}
