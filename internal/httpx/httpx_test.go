package httpx

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func newTestRouter(logger *zap.Logger, handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestID())
	router.GET("/test", handler)
	return router
}

func TestRequestIDMiddleware(t *testing.T) {
	cases := []struct {
		name     string
		incoming string
		wantSame bool
	}{
		{name: "missing", incoming: "", wantSame: false},
		{name: "valid", incoming: "req-ABC_123.4", wantSame: true},
		{name: "spaces", incoming: "bad id", wantSame: false},
		{name: "newline", incoming: "bad\nid", wantSame: false},
		{name: "too long", incoming: strings.Repeat("a", 129), wantSame: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotContextID string
			router := newTestRouter(nil, func(c *gin.Context) {
				gotContextID = RequestIDFromContext(c.Request.Context())
				c.Status(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			if tc.incoming != "" {
				req.Header.Set(RequestIDHeader, tc.incoming)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			headerID := rec.Header().Get(RequestIDHeader)
			if headerID == "" {
				t.Fatal("response is missing X-Request-ID")
			}
			if !requestIDPattern.MatchString(headerID) {
				t.Fatalf("request ID %q does not match the safe pattern", headerID)
			}
			if gotContextID != headerID {
				t.Fatalf("context request ID = %q, header = %q", gotContextID, headerID)
			}
			if tc.wantSame && headerID != tc.incoming {
				t.Fatalf("request ID = %q, want incoming %q", headerID, tc.incoming)
			}
			if !tc.wantSame && headerID == tc.incoming {
				t.Fatalf("unsafe request ID %q must be replaced", tc.incoming)
			}
		})
	}
}

func TestRequestIDGeneratesUniqueHexIDs(t *testing.T) {
	router := newTestRouter(nil, func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	seen := make(map[string]bool)
	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))
		id := rec.Header().Get(RequestIDHeader)
		if len(id) != 32 {
			t.Fatalf("generated request ID length = %d, want 32", len(id))
		}
		if _, err := hex.DecodeString(id); err != nil {
			t.Fatalf("generated request ID %q is not hex: %v", id, err)
		}
		if seen[id] {
			t.Fatalf("generated request ID %q was repeated", id)
		}
		seen[id] = true
	}
}

func TestErrorHidesInternalDetailsAndLogsIt(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)
	internalErr := errors.New("telegram token=secret-value")
	router := newTestRouter(logger, func(c *gin.Context) {
		Error(c, logger, http.StatusInternalServerError, "could not load file", internalErr)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(RequestIDHeader, "req-123")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Error != "could not load file" {
		t.Fatalf("body error = %q", body.Error)
	}
	if body.RequestID != "req-123" {
		t.Fatalf("body request_id = %q, want req-123", body.RequestID)
	}
	if strings.Contains(rec.Body.String(), "secret-value") || strings.Contains(rec.Body.String(), "telegram") {
		t.Fatalf("response leaked internal error: %s", rec.Body.String())
	}

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("log entries = %d, want 1", len(entries))
	}
	entry := entries[0]
	if entry.Level != zapcore.ErrorLevel || entry.Message != "request failed" {
		t.Fatalf("log entry level=%v message=%q", entry.Level, entry.Message)
	}
	fields := entry.ContextMap()
	if fmt.Sprint(fields["request_id"]) != "req-123" {
		t.Fatalf("logged request_id = %v", fields["request_id"])
	}
	if !strings.Contains(fmt.Sprint(fields["error"]), "secret-value") {
		t.Fatalf("logged error = %v, want the real error", fields["error"])
	}
	if fmt.Sprint(fields["status"]) != "500" {
		t.Fatalf("logged status = %v, want 500", fields["status"])
	}
}

func TestErrorWithNoInternalErrorUsesStatusText(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)
	router := newTestRouter(logger, func(c *gin.Context) {
		Error(c, logger, http.StatusNotFound, "", nil)
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Error != http.StatusText(http.StatusNotFound) {
		t.Fatalf("body error = %q, want %q", body.Error, http.StatusText(http.StatusNotFound))
	}
	if logs.Len() != 0 {
		t.Fatalf("log entries = %d, want 0", logs.Len())
	}
}

func TestErrorNormalizesInvalidStatus(t *testing.T) {
	router := newTestRouter(nil, func(c *gin.Context) {
		Error(c, nil, http.StatusOK, "safe message", nil)
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestErrorDoesNotWriteAfterResponseStarted(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)
	router := newTestRouter(logger, func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
		Error(c, logger, http.StatusInternalServerError, "safe message", errors.New("late error"))
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "ok" {
		t.Fatalf("body = %q, want ok", rec.Body.String())
	}
	if logs.Len() != 1 {
		t.Fatalf("log entries = %d, want 1", logs.Len())
	}
}
