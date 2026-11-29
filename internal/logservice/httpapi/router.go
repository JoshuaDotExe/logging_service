package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"logging-service/internal/authoriser"
	"logging-service/internal/logservice"
	"logging-service/internal/tokenhandler"

	"github.com/gin-gonic/gin"
)

const requestTimeout = 10 * time.Second

type routerConfig struct {
	verifier       tokenhandler.TokenVerifier
	accounts       tokenhandler.AccountReader
	followInterval time.Duration
	maxFollowers   int
}

type RouterOption func(*routerConfig)

// WithAccountAuth enables the read-only routes for logged-in accounts.
func WithAccountAuth(verifier tokenhandler.TokenVerifier, accounts tokenhandler.AccountReader) RouterOption {
	return func(c *routerConfig) { c.verifier, c.accounts = verifier, accounts }
}

// withDeadline bounds ordinary requests. Live routes skip it because they
// stay open until the client leaves or their credential stops being valid.
func withDeadline(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	c.Next()
}

func NewRouter(
	service *logservice.Service,
	authorizer authoriser.Authorizer,
	logger *slog.Logger,
	options ...RouterOption,
) *gin.Engine {
	config := routerConfig{followInterval: followInterval, maxFollowers: maxFollowersPerAccount}
	for _, option := range options {
		option(&config)
	}

	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery())
	router.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		c.Next()
	})

	handlers := &Handlers{
		service:    service,
		authorizer: authorizer,
		logger:     logger,
		followers:  newFollowerLimiter(config.maxFollowers),
		interval:   config.followInterval,
	}

	router.GET("/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "pong"})
	})

	router.POST(
		"/logs",
		withDeadline,
		handlers.requireAuthorization(authoriser.ScopeWrite),
		handlers.ingest,
	)

	router.GET(
		"/logs",
		withDeadline,
		handlers.requireAuthorization(authoriser.ScopeRead),
		handlers.getLogs,
	)

	router.GET(
		"/logs/live",
		handlers.requireAuthorization(authoriser.ScopeRead),
		handlers.followLogs,
	)

	if config.verifier != nil && config.accounts != nil {
		account := tokenhandler.RequireAccount(config.verifier, config.accounts, logger)
		handlers.accounts = config.accounts
		router.GET("/logs/streams/:id", withDeadline, account, handlers.getStreamLogs)
		router.GET("/logs/streams/:id/live", account, handlers.followStreamLogs)
	}

	router.DELETE(
		"/log",
		withDeadline,
		handlers.requireAuthorization(authoriser.ScopeDelete),
		handlers.deleteLog,
	)

	router.DELETE(
		"/logs",
		withDeadline,
		handlers.requireAuthorization(authoriser.ScopeDelete),
		handlers.deleteLogsByStream,
	)

	router.DELETE(
		"/logs/account",
		withDeadline,
		handlers.requireAuthorization(authoriser.ScopeDelete),
		handlers.deleteLogsByStream,
	)

	return router
}
