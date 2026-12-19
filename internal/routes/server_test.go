package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/admin"
	"EverythingSuckz/fsb/internal/auth"
	"EverythingSuckz/fsb/internal/httpx"
	"EverythingSuckz/fsb/internal/links"
	"EverythingSuckz/fsb/internal/metrics"
	"EverythingSuckz/fsb/internal/store"
	"EverythingSuckz/fsb/internal/stream"
	"EverythingSuckz/fsb/internal/types"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type fakeProvider struct {
	mu   sync.Mutex
	data []byte
	file *types.File
}

func (p *fakeProvider) Open(ctx context.Context, messageID int) (*FileResource, error) {
	p.mu.Lock()
	file := *p.file
	data := p.data
	p.mu.Unlock()
	file.FileSize = int64(len(data))
	res := &FileResource{File: &file}
	res.Stream = func(ctx context.Context, start, end int64) (io.ReadCloser, error) {
		return stream.NewSourcePipe(ctx, file.ID, start, end, zap.NewNop(), func(_ context.Context, off, limit int64) ([]byte, error) {
			if off >= int64(len(data)) {
				return nil, nil
			}
			finish := off + limit
			if finish > int64(len(data)) {
				finish = int64(len(data))
			}
			out := make([]byte, finish-off)
			copy(out, data[off:finish])
			return out, nil
		})
	}
	res.Photo = func(context.Context) ([]byte, error) {
		out := make([]byte, len(data))
		copy(out, data)
		return out, nil
	}
	return res, nil
}

type integrationEnv struct {
	t         *testing.T
	ctx       context.Context
	store     *store.Store
	access    *access.Manager
	links     *links.Manager
	admin     *admin.Service
	adminHTTP *admin.HTTP
	provider  *fakeProvider
	server    *Server
	router    *gin.Engine
	metrics   *metrics.Metrics
	limiter   *httpx.RateLimiter
	streams   *httpx.ActiveStreams
	ownerID   int64
	adminID   int64
}

func newIntegrationEnv(t *testing.T, data []byte) *integrationEnv {
	t.Helper()
	oldCfg := *config.ValueOf
	t.Cleanup(func() { *config.ValueOf = oldCfg })
	config.ValueOf.HashLength = 12
	config.ValueOf.AllowLegacyLinks = false
	config.ValueOf.StreamConcurrency = 2
	config.ValueOf.StreamBufferCount = 2
	config.ValueOf.StreamTimeoutSec = 5
	config.ValueOf.StreamMaxRetries = 2
	config.ValueOf.StreamCacheSizeMB = 0
	config.ValueOf.StreamCacheTTLSec = 0
	config.ValueOf.Host = "http://example.com"
	config.ValueOf.SecureCookies = false
	config.ValueOf.HashSecret = "test-secret"
	config.ValueOf.BotToken = "test-bot"
	config.ValueOf.ApiHash = "test-api"
	oldMetrics := metrics.Default
	t.Cleanup(func() { metrics.Default = oldMetrics })

	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fsb.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	m := metrics.New("test")
	metrics.Default = m
	e := &integrationEnv{
		t:       t,
		ctx:     ctx,
		store:   st,
		ownerID: 1001,
		adminID: 1002,
		metrics: m,
	}
	e.access = access.NewManager(store.NewUsersRepo(st), []int64{e.ownerID}, []int64{e.adminID}, access.Limits{}, true)
	e.links = links.NewManager(store.NewLinksRepo(st), e.access, 0)
	e.admin = admin.NewService(store.NewAdminRepo(st), e.access, e.links, admin.Options{
		Enabled:       true,
		APIToken:      "secret-api-token",
		SecureCookies: false,
		Host:          "http://example.com",
		ActiveStreams: func() int64 { return 0 },
	})
	e.adminHTTP = admin.NewHTTP(e.admin, zap.NewNop())
	truncated := data
	if len(truncated) > 1<<20 {
		truncated = truncated[:1<<20]
	}
	e.provider = &fakeProvider{
		data: data,
		file: &types.File{
			ID:       77,
			FileName: "video.mp4",
			MimeType: "video/mp4",
			FileSize: int64(len(truncated)),
			Date:     time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		},
	}
	e.limiter = httpx.NewRateLimiter(10000, 10000, 10000, 10000, m)
	e.streams = httpx.NewActiveStreams(100, 100, m)
	deps := ServerDeps{
		Log:         zap.NewNop(),
		Version:     "test",
		StartTime:   time.Now(),
		Links:       e.links,
		Access:      e.access,
		Admin:       e.admin,
		AdminHTTP:   e.adminHTTP,
		Streams:     e.streams,
		RateLimiter: e.limiter,
		Metrics:     m,
		Provider:    e.provider,
		Store:       st,
	}
	e.server = NewServer(deps)
	e.router = gin.New()
	e.server.Register(e.router)
	t.Cleanup(func() {
		e.server.Close()
		e.adminHTTP.Close()
		e.limiter.Stop()
		_ = st.Close()
	})
	return e
}

func (e *integrationEnv) createLink(req links.CreateRequest) (*links.Link, string) {
	e.t.Helper()
	if req.OwnerID == 0 {
		req.OwnerID = e.ownerID
	}
	if req.MessageID == 0 {
		req.MessageID = 10
	}
	if req.FileID == 0 {
		req.FileID = 77
	}
	if req.FileName == "" {
		req.FileName = "video.mp4"
	}
	if req.MimeType == "" {
		req.MimeType = "video/mp4"
	}
	if req.FileSize == 0 {
		req.FileSize = int64(len(e.provider.data))
	}
	link, token, err := e.links.Create(e.ctx, req)
	if err != nil {
		e.t.Fatalf("create link: %v", err)
	}
	return link, token
}

func (e *integrationEnv) do(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func streamRequest(messageID int, token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/stream/"+itoa(messageID)+"?hash="+token, nil)
	req.RemoteAddr = "192.0.2.10:12345"
	return req
}

func itoa(v int) string {
	return strconv.Itoa(v)
}

func cookieFrom(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func TestStreamFullRangeETagAndCacheHeaders(t *testing.T) {
	data := bytes.Repeat([]byte("abcdefghij"), 20)
	e := newIntegrationEnv(t, data)
	link, token := e.createLink(links.CreateRequest{})

	rec := e.do(streamRequest(10, token))
	if rec.Code != http.StatusOK {
		t.Fatalf("stream status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), data) {
		t.Fatalf("stream body differs, got %d bytes want %d", rec.Body.Len(), len(data))
	}
	etag := rec.Header().Get("ETag")
	if etag == "" || !strings.HasPrefix(etag, `"`) {
		t.Fatalf("missing ETag: %q", etag)
	}
	if rec.Header().Get("Last-Modified") != "Fri, 02 Jan 2026 03:04:05 GMT" {
		t.Fatalf("Last-Modified = %q", rec.Header().Get("Last-Modified"))
	}
	if rec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("Accept-Ranges = %q", rec.Header().Get("Accept-Ranges"))
	}
	cookie := cookieFrom(rec, "fsb_dl_"+strconv.FormatInt(link.ID, 10))
	if cookie == nil {
		t.Fatal("download cookie was not set")
	}

	rangeReq := streamRequest(10, token)
	rangeReq.Header.Set("Range", "bytes=10-29")
	rangeReq.AddCookie(cookie)
	rangeRec := e.do(rangeReq)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d body=%s", rangeRec.Code, rangeRec.Body.String())
	}
	if !bytes.Equal(rangeRec.Body.Bytes(), data[10:30]) {
		t.Fatalf("range body = %q, want %q", rangeRec.Body.Bytes(), data[10:30])
	}
	if rangeRec.Header().Get("Content-Range") != "bytes 10-29/200" {
		t.Fatalf("Content-Range = %q", rangeRec.Header().Get("Content-Range"))
	}

	ifNoneReq := streamRequest(10, token)
	ifNoneReq.Header.Set("If-None-Match", etag)
	ifNoneRec := e.do(ifNoneReq)
	if ifNoneRec.Code != http.StatusNotModified || ifNoneRec.Body.Len() != 0 {
		t.Fatalf("If-None-Match status=%d bytes=%d", ifNoneRec.Code, ifNoneRec.Body.Len())
	}

	badIfRange := streamRequest(10, token)
	badIfRange.Header.Set("Range", "bytes=0-9")
	badIfRange.Header.Set("If-Range", `"wrong"`)
	badRec := e.do(badIfRange)
	if badRec.Code != http.StatusOK || !bytes.Equal(badRec.Body.Bytes(), data) {
		t.Fatalf("bad If-Range must return full 200, got %d", badRec.Code)
	}

	goodIfRange := streamRequest(10, token)
	goodIfRange.Header.Set("Range", "bytes=0-9")
	goodIfRange.Header.Set("If-Range", etag)
	goodRec := e.do(goodIfRange)
	if goodRec.Code != http.StatusPartialContent || !bytes.Equal(goodRec.Body.Bytes(), data[:10]) {
		t.Fatalf("good If-Range status=%d", goodRec.Code)
	}
}

func TestStreamRevokeAndExpiry(t *testing.T) {
	data := []byte("0123456789")
	e := newIntegrationEnv(t, data)
	link, token := e.createLink(links.CreateRequest{})
	if err := e.links.Revoke(e.ctx, link.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if rec := e.do(streamRequest(10, token)); rec.Code != http.StatusGone {
		t.Fatalf("revoked link status = %d, want 410", rec.Code)
	}

	link2, token2 := e.createLink(links.CreateRequest{})
	expired := time.Now().UTC().Add(-time.Minute)
	if err := e.links.UpdatePolicy(e.ctx, link2.ID, links.PolicyUpdate{ExpiresAt: &expired}); err != nil {
		t.Fatalf("expire: %v", err)
	}
	if rec := e.do(streamRequest(10, token2)); rec.Code != http.StatusGone {
		t.Fatalf("expired link status = %d, want 410", rec.Code)
	}
}

func TestStreamPINUnlockAndNoStore(t *testing.T) {
	data := []byte("pin-protected-data")
	e := newIntegrationEnv(t, data)
	pinHash, err := auth.HashPIN("2468")
	if err != nil {
		t.Fatalf("hash pin: %v", err)
	}
	pinLink, token := e.createLink(links.CreateRequest{PinHash: pinHash})

	rec := e.do(streamRequest(10, token))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("PIN prompt status = %d, want 401", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "<form") {
		t.Fatal("PIN prompt must include an unlock form")
	}

	wrongHeader := streamRequest(10, token)
	wrongHeader.Header.Set("X-Link-Pin", "0000")
	if rec := e.do(wrongHeader); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong PIN header status = %d, want 403", rec.Code)
	}

	rightHeader := streamRequest(10, token)
	rightHeader.Header.Set("X-Link-Pin", "2468")
	rec = e.do(rightHeader)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), data) {
		t.Fatalf("correct PIN header status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("PIN link Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	form := httptest.NewRequest(http.MethodPost, "/stream/10?hash="+token, strings.NewReader("pin=2468"))
	form.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	form.RemoteAddr = "192.0.2.11:12345"
	formRec := e.do(form)
	if formRec.Code != http.StatusSeeOther {
		t.Fatalf("unlock POST status = %d body=%s", formRec.Code, formRec.Body.String())
	}
	pinCookie := cookieFrom(formRec, "fsb_pin_"+strconv.FormatInt(pinLink.ID, 10))
	if pinCookie == nil {
		t.Fatal("PIN unlock did not set a cookie")
	}
	unlocked := streamRequest(10, token)
	unlocked.AddCookie(pinCookie)
	unlockedRec := e.do(unlocked)
	if unlockedRec.Code != http.StatusOK || !bytes.Equal(unlockedRec.Body.Bytes(), data) {
		t.Fatalf("unlocked stream status=%d body=%q", unlockedRec.Code, unlockedRec.Body.String())
	}
}

func TestStreamDownloadLimitOneTimeAndQuota(t *testing.T) {
	data := []byte("one-time-download")
	e := newIntegrationEnv(t, data)
	limitedLink, token := e.createLink(links.CreateRequest{MaxDownloads: 1})

	first := e.do(streamRequest(10, token))
	if first.Code != http.StatusOK {
		t.Fatalf("first download status = %d", first.Code)
	}
	cookie := cookieFrom(first, "fsb_dl_"+strconv.FormatInt(limitedLink.ID, 10))
	if cookie == nil {
		t.Fatal("first download missing cookie")
	}
	second := e.do(streamRequest(10, token))
	if second.Code != http.StatusGone {
		t.Fatalf("second new-client download status = %d, want 410", second.Code)
	}
	rangeReq := streamRequest(10, token)
	rangeReq.Header.Set("Range", "bytes=0-3")
	rangeReq.AddCookie(cookie)
	rangeRec := e.do(rangeReq)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("same-session range status = %d, want 206", rangeRec.Code)
	}

	// Daily link quota is checked in the creation transaction.
	user, err := e.access.Authorize(e.ctx, 2001)
	if err != nil {
		t.Fatalf("authorize quota user: %v", err)
	}
	one := int64(1)
	if _, err := e.access.UpdateUser(e.ctx, user.TelegramID, access.UserUpdate{DailyLinkLimit: &one}); err != nil {
		t.Fatalf("set link quota: %v", err)
	}
	_, _ = e.createLink(links.CreateRequest{OwnerID: user.TelegramID, MessageID: 11})
	if _, _, err := e.links.Create(e.ctx, links.CreateRequest{OwnerID: user.TelegramID, MessageID: 12}); !errors.Is(err, links.ErrQuotaExceeded) {
		t.Fatalf("second link error = %v, want ErrQuotaExceeded", err)
	}

	// Daily byte quota blocks streaming with 429.
	bytesLimit := int64(len(data) - 1)
	byteUser, err := e.access.Authorize(e.ctx, 2002)
	if err != nil {
		t.Fatalf("authorize byte user: %v", err)
	}
	if _, err := e.access.UpdateUser(e.ctx, byteUser.TelegramID, access.UserUpdate{DailyByteLimit: &bytesLimit}); err != nil {
		t.Fatalf("set byte quota: %v", err)
	}
	_, quotaToken := e.createLink(links.CreateRequest{OwnerID: byteUser.TelegramID, MessageID: 13})
	quotaRec := e.do(streamRequest(13, quotaToken))
	if quotaRec.Code != http.StatusTooManyRequests {
		t.Fatalf("byte quota status = %d, want 429", quotaRec.Code)
	}
	if quotaRec.Header().Get("Retry-After") == "" {
		t.Fatal("quota 429 must include Retry-After")
	}
}

func TestStreamBlockedOwnerAndUnknownLink(t *testing.T) {
	e := newIntegrationEnv(t, []byte("blocked-data"))
	link, token := e.createLink(links.CreateRequest{})
	trueValue := true
	if _, err := e.access.UpdateUser(e.ctx, e.ownerID, access.UserUpdate{Blocked: &trueValue}); err != nil {
		t.Fatalf("block owner: %v", err)
	}
	if rec := e.do(streamRequest(10, token)); rec.Code != http.StatusForbidden {
		t.Fatalf("blocked owner status = %d, want 403", rec.Code)
	}
	falseValue := false
	if _, err := e.access.UpdateUser(e.ctx, e.ownerID, access.UserUpdate{Blocked: &falseValue}); err != nil {
		t.Fatalf("unblock owner: %v", err)
	}
	unknownReq := streamRequest(10, strings.Repeat("a", 32))
	if rec := e.do(unknownReq); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown link status = %d, want 404", rec.Code)
	}
	_ = link
}

func TestAdminLoginAPIAndDashboard(t *testing.T) {
	e := newIntegrationEnv(t, []byte("admin-test-data"))
	link, _ := e.createLink(links.CreateRequest{})
	if _, err := e.access.Authorize(e.ctx, 1003); err != nil {
		t.Fatalf("create target user: %v", err)
	}

	code, _, err := e.admin.CreateLoginCode(e.ctx, e.ownerID, e.ownerID)
	if err != nil {
		t.Fatalf("create login code: %v", err)
	}
	body := strings.NewReader(`{"code":"` + code + `"}`)
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/login", body)
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.RemoteAddr = "192.0.2.20:12345"
	loginRec := e.do(loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d body=%s", loginRec.Code, loginRec.Body.String())
	}
	sessionCookie := cookieFrom(loginRec, admin.CookieName)
	if sessionCookie == nil || !sessionCookie.HttpOnly {
		t.Fatal("login must set HttpOnly admin cookie")
	}
	if sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("admin cookie SameSite = %v, want Strict", sessionCookie.SameSite)
	}
	var loginBody struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginBody); err != nil || loginBody.CSRFToken == "" {
		t.Fatalf("login response csrf missing: %v body=%s", err, loginRec.Body.String())
	}

	// One-time code cannot be reused.
	reuseReq := httptest.NewRequest(http.MethodPost, "/api/v1/login", strings.NewReader(`{"code":"`+code+`"}`))
	reuseReq.Header.Set("Content-Type", "application/json")
	reuseReq.RemoteAddr = "192.0.2.20:12346"
	if rec := e.do(reuseReq); rec.Code != http.StatusUnauthorized {
		t.Fatalf("reused code status = %d, want 401", rec.Code)
	}

	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meReq.AddCookie(sessionCookie)
	meRec := e.do(meReq)
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), "owner") {
		t.Fatalf("me status=%d body=%s", meRec.Code, meRec.Body.String())
	}

	overviewReq := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	overviewReq.AddCookie(sessionCookie)
	if rec := e.do(overviewReq); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "links") {
		t.Fatalf("overview status=%d body=%s", rec.Code, rec.Body.String())
	}

	linksReq := httptest.NewRequest(http.MethodGet, "/api/v1/links?status=active&search=video", nil)
	linksReq.AddCookie(sessionCookie)
	linksRec := e.do(linksReq)
	if linksRec.Code != http.StatusOK || !strings.Contains(linksRec.Body.String(), "video.mp4") {
		t.Fatalf("links status=%d body=%s", linksRec.Code, linksRec.Body.String())
	}

	// Mutating request without CSRF is rejected.
	revokeNoCSRF := httptest.NewRequest(http.MethodPost, "/api/v1/links/"+itoa(int(link.ID))+"/revoke", nil)
	revokeNoCSRF.AddCookie(sessionCookie)
	if rec := e.do(revokeNoCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", rec.Code)
	}
	revokeReq := httptest.NewRequest(http.MethodPost, "/api/v1/links/"+itoa(int(link.ID))+"/revoke", nil)
	revokeReq.AddCookie(sessionCookie)
	revokeReq.Header.Set("X-CSRF-Token", loginBody.CSRFToken)
	if rec := e.do(revokeReq); rec.Code != http.StatusOK {
		t.Fatalf("revoke status=%d body=%s", rec.Code, rec.Body.String())
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/links/"+itoa(int(link.ID)), strings.NewReader(`{"max_downloads":5}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.AddCookie(sessionCookie)
	patchReq.Header.Set("X-CSRF-Token", loginBody.CSRFToken)
	if rec := e.do(patchReq); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"max_downloads":5`) {
		t.Fatalf("patch link status=%d body=%s", rec.Code, rec.Body.String())
	}

	usersReq := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	usersReq.AddCookie(sessionCookie)
	if rec := e.do(usersReq); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "1001") {
		t.Fatalf("users status=%d body=%s", rec.Code, rec.Body.String())
	}

	patchUserReq := httptest.NewRequest(http.MethodPatch, "/api/v1/users/1003", strings.NewReader(`{"blocked":true}`))
	patchUserReq.Header.Set("Content-Type", "application/json")
	patchUserReq.AddCookie(sessionCookie)
	patchUserReq.Header.Set("X-CSRF-Token", loginBody.CSRFToken)
	if rec := e.do(patchUserReq); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"blocked":true`) {
		t.Fatalf("patch user status=%d body=%s", rec.Code, rec.Body.String())
	}

	bearerReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	bearerReq.Header.Set("Authorization", "Bearer secret-api-token")
	if rec := e.do(bearerReq); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "owner") {
		t.Fatalf("bearer me status=%d body=%s", rec.Code, rec.Body.String())
	}
	badBearer := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	badBearer.Header.Set("Authorization", "Bearer wrong")
	if rec := e.do(badBearer); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad bearer status = %d, want 401", rec.Code)
	}

	dashReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	dashRec := e.do(dashReq)
	if dashRec.Code != http.StatusOK || !strings.Contains(dashRec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("admin dashboard status=%d csp=%q", dashRec.Code, dashRec.Header().Get("Content-Security-Policy"))
	}
	assetReq := httptest.NewRequest(http.MethodGet, "/admin/assets/app.js", nil)
	if rec := e.do(assetReq); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "api/v1") {
		t.Fatalf("admin asset status=%d", rec.Code)
	}
}

func TestHealthReadinessAndRateLimit(t *testing.T) {
	e := newIntegrationEnv(t, []byte("health-data"))
	if rec := e.do(httptest.NewRequest(http.MethodGet, "/healthz", nil)); rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", rec.Code)
	}
	if rec := e.do(httptest.NewRequest(http.MethodGet, "/readyz", nil)); rec.Code != http.StatusOK {
		t.Fatalf("readyz status = %d body=%s", rec.Code, rec.Body.String())
	}
	e.server.deps.ReadyCheck = func(context.Context) error { return errors.New("workers down") }
	if rec := e.do(httptest.NewRequest(http.MethodGet, "/readyz", nil)); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("not-ready status = %d, want 503", rec.Code)
	}
	e.server.deps.ReadyCheck = nil

	// Replace the route limiter with a strict one-request bucket.
	_ = e.links
	e.server.deps.RateLimiter = httpx.NewRateLimiter(0.001, 1, 0.001, 1, e.metrics)
	e.router = gin.New()
	e.server.Register(e.router)
	_, token := e.createLink(links.CreateRequest{MessageID: 21})
	rec1 := e.do(streamRequest(21, token))
	rec2 := e.do(streamRequest(21, token))
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request status=%d rec1=%d, want 429", rec2.Code, rec1.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatal("429 must include Retry-After")
	}
}
