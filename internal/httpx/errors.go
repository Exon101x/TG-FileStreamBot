package httpx

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// ErrorResponse is the safe JSON body returned to clients.
type ErrorResponse struct {
	Error     string `json:"error"`
	RequestID string `json:"request_id,omitempty"`
}

// Error logs the real error and writes a safe response. Internal error text
// is never sent to the client.
func Error(c *gin.Context, logger *zap.Logger, status int, publicMessage string, err error) {
	if status < http.StatusBadRequest || status > 599 {
		status = http.StatusInternalServerError
	}
	if publicMessage == "" {
		publicMessage = http.StatusText(status)
		if publicMessage == "" {
			publicMessage = "request failed"
		}
	}

	requestID := RequestIDFromContext(c.Request.Context())
	if logger != nil && err != nil {
		fields := []zap.Field{zap.Int("status", status), zap.Error(err)}
		if requestID != "" {
			fields = append(fields, zap.String("request_id", requestID))
		}
		if status >= http.StatusInternalServerError {
			logger.Error("request failed", fields...)
		} else {
			logger.Warn("request failed", fields...)
		}
	}

	if c.Writer.Written() {
		c.Abort()
		return
	}
	c.AbortWithStatusJSON(status, ErrorResponse{
		Error:     publicMessage,
		RequestID: requestID,
	})
}
