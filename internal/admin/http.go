package admin

import (
	"crypto/subtle"
	"embed"
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/httpx"
	"EverythingSuckz/fsb/internal/links"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

//go:embed assets/*
var assetFS embed.FS

const cspHeader = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// HTTP serves the admin API and embedded dashboard.
type HTTP struct {
	service *Service
	log     *zap.Logger
	login   *httpx.KeyLimiter
}

// NewHTTP creates the admin HTTP handler.
func NewHTTP(service *Service, log *zap.Logger) *HTTP {
	return &HTTP{
		service: service,
		log:     log,
		login:   httpx.NewKeyLimiter(0.2, 5, 4096, 10*time.Minute),
	}
}

// Close stops limiter cleanup.
func (h *HTTP) Close() {
	if h != nil && h.login != nil {
		h.login.Stop()
	}
}

func securityHeaders(c *gin.Context) {
	c.Header("Content-Security-Policy", cspHeader)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Frame-Options", "DENY")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "no-store")
	c.Next()
}

// Register mounts dashboard and API routes.
func (h *HTTP) Register(r *gin.Engine) {
	adminGroup := r.Group("/admin", securityHeaders)
	adminGroup.GET("", h.serveIndex)
	adminGroup.GET("/", h.serveIndex)
	adminGroup.GET("/assets/:name", h.serveAsset)

	api := r.Group("/api/v1", securityHeaders)
	api.POST("/login", h.loginHandler)
	api.POST("/logout", h.logoutHandler)
	api.GET("/me", h.meHandler)
	api.GET("/overview", h.overviewHandler)
	api.GET("/links", h.linksHandler)
	api.POST("/links/:id/revoke", h.revokeLinkHandler)
	api.PATCH("/links/:id", h.patchLinkHandler)
	api.GET("/users", h.usersHandler)
	api.PATCH("/users/:id", h.patchUserHandler)
}

func (h *HTTP) serveIndex(c *gin.Context) {
	data, err := assetFS.ReadFile("assets/index.html")
	if err != nil {
		httpx.Error(c, h.log, http.StatusInternalServerError, "dashboard unavailable", err)
		return
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(data)
}

func (h *HTTP) serveAsset(c *gin.Context) {
	name := c.Param("name")
	if name != "app.js" && name != "style.css" {
		httpx.Error(c, h.log, http.StatusNotFound, "", nil)
		return
	}
	data, err := fs.ReadFile(assetFS, "assets/"+name)
	if err != nil {
		httpx.Error(c, h.log, http.StatusNotFound, "", nil)
		return
	}
	if strings.HasSuffix(name, ".js") {
		c.Header("Content-Type", "application/javascript; charset=utf-8")
	} else {
		c.Header("Content-Type", "text/css; charset=utf-8")
	}
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(data)
}

func (h *HTTP) authenticate(c *gin.Context) (*Principal, bool) {
	if header := strings.TrimSpace(c.GetHeader("Authorization")); header != "" {
		const prefix = "Bearer "
		if !strings.HasPrefix(header, prefix) {
			httpx.Error(c, h.log, http.StatusUnauthorized, "authentication required", nil)
			return nil, false
		}
		token := strings.TrimSpace(strings.TrimPrefix(header, prefix))
		if !h.service.AuthenticateBearer(token) {
			httpx.Error(c, h.log, http.StatusUnauthorized, "authentication required", nil)
			return nil, false
		}
		return &Principal{UserID: 0, Role: access.RoleOwner, Bearer: true}, true
	}
	token, err := c.Cookie(CookieName)
	if err != nil || token == "" {
		httpx.Error(c, h.log, http.StatusUnauthorized, "authentication required", nil)
		return nil, false
	}
	principal, err := h.service.Authenticate(c.Request.Context(), token)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, ErrForbidden) {
			status = http.StatusForbidden
		}
		httpx.Error(c, h.log, status, "authentication required", err)
		return nil, false
	}
	return principal, true
}

func (h *HTTP) checkCSRF(c *gin.Context, principal *Principal) bool {
	if principal.Bearer {
		return true
	}
	if err := CheckOrigin(c.GetHeader("Origin"), c.Request.Host); err != nil {
		httpx.Error(c, h.log, http.StatusForbidden, "invalid request origin", err)
		return false
	}
	token := c.GetHeader("X-CSRF-Token")
	if token == "" || principal.CSRFToken == "" || len(token) != len(principal.CSRFToken) ||
		subtle.ConstantTimeCompare([]byte(token), []byte(principal.CSRFToken)) != 1 {
		httpx.Error(c, h.log, http.StatusForbidden, "invalid csrf token", ErrCSRF)
		return false
	}
	return true
}

func (h *HTTP) loginHandler(c *gin.Context) {
	if !h.service.Available() {
		httpx.Error(c, h.log, http.StatusNotFound, "admin is disabled", nil)
		return
	}
	ip := httpx.ClientIPFromContext(c)
	if ok, delay := h.login.Allow(ip); !ok {
		c.Header("Retry-After", strconv.Itoa(max(1, int(delay.Seconds()))))
		httpx.Error(c, h.log, http.StatusTooManyRequests, "too many login attempts", nil)
		return
	}
	if err := CheckOrigin(c.GetHeader("Origin"), c.Request.Host); err != nil {
		httpx.Error(c, h.log, http.StatusForbidden, "invalid request origin", err)
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		httpx.Error(c, h.log, http.StatusBadRequest, "invalid request body", err)
		return
	}
	token, principal, user, err := h.service.ExchangeLoginCode(c.Request.Context(), body.Code)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, ErrForbidden) {
			status = http.StatusForbidden
		}
		httpx.Error(c, h.log, status, "invalid login code", err)
		return
	}
	maxAge := int(DefaultSessionTTL.Seconds())
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.service.SecureCookies(),
		SameSite: http.SameSiteStrictMode,
	})
	c.JSON(http.StatusOK, gin.H{
		"user":       userResponse(user),
		"csrf_token": principal.CSRFToken,
	})
}

func (h *HTTP) logoutHandler(c *gin.Context) {
	if err := CheckOrigin(c.GetHeader("Origin"), c.Request.Host); err != nil {
		httpx.Error(c, h.log, http.StatusForbidden, "invalid request origin", err)
		return
	}
	if token, err := c.Cookie(CookieName); err == nil && token != "" {
		_ = h.service.Logout(c.Request.Context(), token)
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.service.SecureCookies(),
		SameSite: http.SameSiteStrictMode,
	})
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type userJSON struct {
	TelegramID     int64  `json:"telegram_id"`
	Username       string `json:"username"`
	Role           string `json:"role"`
	Blocked        bool   `json:"blocked"`
	DailyLinkLimit int64  `json:"daily_link_limit"`
	DailyByteLimit int64  `json:"daily_byte_limit"`
}

func userResponse(u *access.User) userJSON {
	if u == nil {
		return userJSON{Role: string(access.RoleOwner)}
	}
	return userJSON{
		TelegramID:     u.TelegramID,
		Username:       u.Username,
		Role:           string(u.Role),
		Blocked:        u.Blocked,
		DailyLinkLimit: u.DailyLinkLimit,
		DailyByteLimit: u.DailyByteLimit,
	}
}

func (h *HTTP) meHandler(c *gin.Context) {
	principal, ok := h.authenticate(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user": gin.H{
			"telegram_id": principal.UserID,
			"role":        string(principal.Role),
		},
		"csrf_token": principal.CSRFToken,
		"permissions": gin.H{
			"view_admin":   principal.Role.CanViewAdmin(),
			"manage_links": principal.Role.CanManageLinks(),
			"manage_users": principal.Role.CanManageUsers(),
			"broadcast":    principal.Role.CanBroadcast(),
		},
	})
}

func (h *HTTP) overviewHandler(c *gin.Context) {
	if _, ok := h.authenticate(c); !ok {
		return
	}
	overview, err := h.service.Overview(c.Request.Context())
	if err != nil {
		httpx.Error(c, h.log, http.StatusInternalServerError, "could not load overview", err)
		return
	}
	c.JSON(http.StatusOK, overview)
}

type linkJSON struct {
	ID            int64      `json:"id"`
	MessageID     int        `json:"message_id"`
	OwnerID       int64      `json:"owner_id"`
	FileName      string     `json:"file_name"`
	MimeType      string     `json:"mime_type"`
	FileSize      int64      `json:"file_size"`
	ExpiresAt     *time.Time `json:"expires_at"`
	MaxDownloads  int64      `json:"max_downloads"`
	DownloadCount int64      `json:"download_count"`
	BytesServed   int64      `json:"bytes_served"`
	RevokedAt     *time.Time `json:"revoked_at"`
	CreatedAt     time.Time  `json:"created_at"`
	Status        string     `json:"status"`
	OneTime       bool       `json:"one_time"`
	PINProtected  bool       `json:"pin_protected"`
}

func linkResponse(l links.Link) linkJSON {
	return linkJSON{
		ID:            l.ID,
		MessageID:     l.MessageID,
		OwnerID:       l.OwnerID,
		FileName:      l.FileName,
		MimeType:      l.MimeType,
		FileSize:      l.FileSize,
		ExpiresAt:     l.ExpiresAt,
		MaxDownloads:  l.MaxDownloads,
		DownloadCount: l.DownloadCount,
		BytesServed:   l.BytesServed,
		RevokedAt:     l.RevokedAt,
		CreatedAt:     l.CreatedAt,
		Status:        string(l.Status(time.Now().UTC())),
		OneTime:       l.IsOneTime(),
		PINProtected:  l.PinHash != "",
	}
}

func (h *HTTP) linksHandler(c *gin.Context) {
	if _, ok := h.authenticate(c); !ok {
		return
	}
	filter := links.ListFilter{}
	filter.Search = strings.TrimSpace(c.Query("search"))
	if raw := c.Query("cursor"); raw != "" {
		cursor, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || cursor < 0 {
			httpx.Error(c, h.log, http.StatusBadRequest, "invalid cursor", err)
			return
		}
		filter.Cursor = cursor
	}
	if raw := c.Query("owner"); raw != "" {
		owner, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || owner < 0 {
			httpx.Error(c, h.log, http.StatusBadRequest, "invalid owner", err)
			return
		}
		filter.OwnerID = owner
	}
	if raw := c.Query("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			httpx.Error(c, h.log, http.StatusBadRequest, "invalid limit", err)
			return
		}
		filter.Limit = limit
	}
	if raw := strings.TrimSpace(c.Query("status")); raw != "" {
		switch links.Status(raw) {
		case links.StatusActive, links.StatusExpired, links.StatusRevoked, links.StatusExhausted:
			filter.Status = links.Status(raw)
		default:
			httpx.Error(c, h.log, http.StatusBadRequest, "invalid status", nil)
			return
		}
	}
	items, err := h.service.Links().List(c.Request.Context(), filter)
	if err != nil {
		httpx.Error(c, h.log, http.StatusInternalServerError, "could not list links", err)
		return
	}
	out := make([]linkJSON, 0, len(items))
	for _, item := range items {
		out = append(out, linkResponse(item))
	}
	var nextCursor int64
	if len(items) > 0 {
		nextCursor = items[len(items)-1].ID
	}
	c.JSON(http.StatusOK, gin.H{"links": out, "next_cursor": nextCursor})
}

func (h *HTTP) revokeLinkHandler(c *gin.Context) {
	principal, ok := h.authenticate(c)
	if !ok {
		return
	}
	if !principal.Role.CanManageLinks() {
		httpx.Error(c, h.log, http.StatusForbidden, "forbidden", nil)
		return
	}
	if !h.checkCSRF(c, principal) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Error(c, h.log, http.StatusBadRequest, "invalid link id", err)
		return
	}
	c.Set("fsb.link_id", id)
	if err := h.service.Links().Revoke(c.Request.Context(), id); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, links.ErrNotFound) {
			status = http.StatusNotFound
		}
		httpx.Error(c, h.log, status, "could not revoke link", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *HTTP) patchLinkHandler(c *gin.Context) {
	principal, ok := h.authenticate(c)
	if !ok {
		return
	}
	if !principal.Role.CanManageLinks() {
		httpx.Error(c, h.log, http.StatusForbidden, "forbidden", nil)
		return
	}
	if !h.checkCSRF(c, principal) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Error(c, h.log, http.StatusBadRequest, "invalid link id", err)
		return
	}
	c.Set("fsb.link_id", id)
	var body struct {
		ExpiresAt    *string `json:"expires_at"`
		MaxDownloads *int64  `json:"max_downloads"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		httpx.Error(c, h.log, http.StatusBadRequest, "invalid request body", err)
		return
	}
	update := links.PolicyUpdate{MaxDownloads: body.MaxDownloads}
	if body.ExpiresAt != nil {
		value := strings.TrimSpace(*body.ExpiresAt)
		if value == "" {
			update.ClearExpiresAt = true
		} else {
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				httpx.Error(c, h.log, http.StatusBadRequest, "expires_at must be RFC3339", err)
				return
			}
			utc := parsed.UTC()
			update.ExpiresAt = &utc
		}
	}
	if err := h.service.Links().UpdatePolicy(c.Request.Context(), id, update); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, links.ErrNotFound) {
			status = http.StatusNotFound
		}
		if status == http.StatusInternalServerError && strings.Contains(err.Error(), "cannot be negative") {
			status = http.StatusBadRequest
		}
		httpx.Error(c, h.log, status, "could not update link", err)
		return
	}
	link, err := h.service.Links().GetByID(c.Request.Context(), id)
	if err != nil {
		httpx.Error(c, h.log, http.StatusInternalServerError, "could not load link", err)
		return
	}
	c.JSON(http.StatusOK, linkResponse(*link))
}

type userListJSON struct {
	userJSON
	LinksCreatedToday int64 `json:"links_created_today"`
	BytesServedToday  int64 `json:"bytes_served_today"`
}

func (h *HTTP) usersHandler(c *gin.Context) {
	if _, ok := h.authenticate(c); !ok {
		return
	}
	limit := 50
	offset := 0
	if raw := c.Query("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 200 {
			limit = v
		}
	}
	if raw := c.Query("offset"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			offset = v
		}
	}
	users, total, err := h.service.Access().ListUsers(c.Request.Context(), limit, offset)
	if err != nil {
		httpx.Error(c, h.log, http.StatusInternalServerError, "could not list users", err)
		return
	}
	day := access.Day(time.Now().UTC())
	out := make([]userListJSON, 0, len(users))
	for i := range users {
		usage, _ := h.service.Access().Usage(c.Request.Context(), users[i].TelegramID, day)
		out = append(out, userListJSON{
			userJSON:          userResponse(&users[i]),
			LinksCreatedToday: usage.LinksCreated,
			BytesServedToday:  usage.BytesServed,
		})
	}
	c.JSON(http.StatusOK, gin.H{"users": out, "total": total, "limit": limit, "offset": offset})
}

func (h *HTTP) patchUserHandler(c *gin.Context) {
	principal, ok := h.authenticate(c)
	if !ok {
		return
	}
	if !principal.Role.CanManageUsers() {
		httpx.Error(c, h.log, http.StatusForbidden, "forbidden", nil)
		return
	}
	if !h.checkCSRF(c, principal) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Error(c, h.log, http.StatusBadRequest, "invalid user id", err)
		return
	}
	c.Set("fsb.user_id", id)
	var body struct {
		Role           *string `json:"role"`
		Blocked        *bool   `json:"blocked"`
		DailyLinkLimit *int64  `json:"daily_link_limit"`
		DailyByteLimit *int64  `json:"daily_byte_limit"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		httpx.Error(c, h.log, http.StatusBadRequest, "invalid request body", err)
		return
	}
	update := access.UserUpdate{
		Blocked:        body.Blocked,
		DailyLinkLimit: body.DailyLinkLimit,
		DailyByteLimit: body.DailyByteLimit,
	}
	if body.Role != nil {
		role, err := access.ParseRole(*body.Role)
		if err != nil {
			httpx.Error(c, h.log, http.StatusBadRequest, "invalid role", err)
			return
		}
		update.Role = &role
	}
	user, err := h.service.Access().UpdateUser(c.Request.Context(), id, update)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, access.ErrUserNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, access.ErrInvalidRole) || strings.Contains(err.Error(), "cannot be negative") {
			status = http.StatusBadRequest
		}
		httpx.Error(c, h.log, status, "could not update user", err)
		return
	}
	c.JSON(http.StatusOK, userResponse(user))
}
