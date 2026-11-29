package postgresstore

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"logging-service/internal/logservice"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	logStreamChannel   = "log_stream"
	notifierRetryDelay = 2 * time.Second
)

var _ logservice.Notifier = (*LogNotifier)(nil)

// LogNotifier fans PostgreSQL LISTEN/NOTIFY wake-ups out to subscribers, so
// followers work across several logservice instances. A wake-up carries only
// the stream ID; followers read the logs themselves.
type LogNotifier struct {
	pool   *pgxpool.Pool
	logger *slog.Logger

	mu          sync.Mutex
	subscribers map[uuid.UUID]map[chan struct{}]struct{}
}

func NewLogNotifier(pool *pgxpool.Pool, logger *slog.Logger) *LogNotifier {
	return &LogNotifier{
		pool:        pool,
		logger:      logger,
		subscribers: map[uuid.UUID]map[chan struct{}]struct{}{},
	}
}

func (n *LogNotifier) Subscribe(streamID uuid.UUID) (<-chan struct{}, func()) {
	wake := make(chan struct{}, 1)
	n.mu.Lock()
	if n.subscribers[streamID] == nil {
		n.subscribers[streamID] = map[chan struct{}]struct{}{}
	}
	n.subscribers[streamID][wake] = struct{}{}
	n.mu.Unlock()
	return wake, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.subscribers[streamID], wake)
		if len(n.subscribers[streamID]) == 0 {
			delete(n.subscribers, streamID)
		}
	}
}

func (n *LogNotifier) wake(streamID uuid.UUID) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for wake := range n.subscribers[streamID] {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (n *LogNotifier) wakeAll() {
	n.mu.Lock()
	ids := make([]uuid.UUID, 0, len(n.subscribers))
	for id := range n.subscribers {
		ids = append(ids, id)
	}
	n.mu.Unlock()
	for _, id := range ids {
		n.wake(id)
	}
}

// Run listens until ctx ends, reconnecting after failures. Followers also
// poll, so a missed notification only delays delivery.
func (n *LogNotifier) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := n.listen(ctx); err != nil && ctx.Err() == nil {
			n.logger.Error("log notification listener failed", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(notifierRetryDelay):
		}
	}
}

func (n *LogNotifier) listen(ctx context.Context) error {
	acquired, err := n.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The connection is closed rather than pooled because it stays in LISTEN
	// state.
	conn := acquired.Hijack()
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+logStreamChannel); err != nil {
		return err
	}
	// Notifications sent while disconnected were missed.
	n.wakeAll()
	for {
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if streamID, err := uuid.Parse(notification.Payload); err == nil {
			n.wake(streamID)
		}
	}
}
