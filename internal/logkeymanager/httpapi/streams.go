package httpapi

import (
	"net/http"

	"logging-service/internal/logkeymanager"
	"logging-service/internal/tokenhandler"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type createStreamRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Stream routes act on the authenticated account only; the account ID is
// never taken from the request.

func (h *Handler) CreateStream(c *gin.Context) {
	var request createStreamRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid log stream request"})
		return
	}
	stream, err := h.service.CreateStream(
		c.Request.Context(), tokenhandler.CurrentAccount(c).ID, request.Name, request.Description,
	)
	if err != nil {
		h.respondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, stream)
}

func (h *Handler) GetStreams(c *gin.Context) {
	streams, err := h.service.GetStreamsByAccountID(c.Request.Context(), tokenhandler.CurrentAccount(c).ID)
	if err != nil {
		h.respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"streams": streams})
}

func (h *Handler) GetStream(c *gin.Context) {
	id, ok := h.streamID(c)
	if !ok {
		return
	}
	stream, err := h.service.GetStream(c.Request.Context(), tokenhandler.CurrentAccount(c).ID, id)
	if err != nil {
		h.respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, stream)
}

func (h *Handler) GetStreamKeys(c *gin.Context) {
	id, ok := h.streamID(c)
	if !ok {
		return
	}
	keys, err := h.service.GetLogKeysByStreamID(c.Request.Context(), tokenhandler.CurrentAccount(c).ID, id)
	if err != nil {
		h.respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"keys": keys})
}

func (h *Handler) DeleteStream(c *gin.Context) {
	id, ok := h.streamID(c)
	if !ok {
		return
	}
	if err := h.service.DeleteStream(c.Request.Context(), tokenhandler.CurrentAccount(c).ID, id); err != nil {
		h.respondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) streamID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil || id == uuid.Nil {
		h.respondError(c, logkeymanager.ErrInvalidStreamID)
		return uuid.Nil, false
	}
	return id, true
}
