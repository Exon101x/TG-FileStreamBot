package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"EverythingSuckz/fsb/config"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func TestContentDisposition(t *testing.T) {
	if got := contentDisposition("inline", ""); got != "inline" {
		t.Fatalf("empty filename = %q", got)
	}
	got := contentDisposition("attachment", `bad"name.txt`)
	if !strings.HasPrefix(got, "attachment;") {
		t.Fatalf("unexpected disposition %q", got)
	}
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("disposition contains a newline: %q", got)
	}
}

func TestGetStreamRouteValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldLength := config.ValueOf.HashLength
	config.ValueOf.HashLength = 6
	defer func() { config.ValueOf.HashLength = oldLength }()

	router := gin.New()
	router.GET("/stream/:messageID", getStreamRoute)

	cases := []struct {
		path string
		code int
	}{
		{"/stream/abc?hash=abcdef", http.StatusBadRequest},
		{"/stream/1", http.StatusBadRequest},
		{"/stream/1?hash=zzzzzz", http.StatusBadRequest},
		{"/stream/0?hash=abcdef", http.StatusBadRequest},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.RemoteAddr = "192.0.2.10:12345"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Fatalf("%s: status = %d, want %d", tc.path, rec.Code, tc.code)
		}
	}
}

func TestAllowStreamRequestLimit(t *testing.T) {
	if log == nil {
		log = zap.NewNop()
	}
	allowed := 0
	for i := 0; i < 25; i++ {
		if allowStreamRequest("203.0.113.77:12345") {
			allowed++
		}
	}
	if allowed < 20 || allowed >= 25 {
		t.Fatalf("allowed %d of 25 requests, expected the per-IP burst limit to block some", allowed)
	}
}
