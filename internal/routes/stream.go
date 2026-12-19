package routes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/auth"
	"EverythingSuckz/fsb/internal/httpx"
	"EverythingSuckz/fsb/internal/links"
	"EverythingSuckz/fsb/internal/types"
	"EverythingSuckz/fsb/internal/utils"

	"github.com/celestix/gotgproto"
	"github.com/gin-gonic/gin"
	"github.com/gotd/td/tg"
	range_parser "github.com/quantumsheep/range-parser"
	"go.uber.org/zap"
)

const (
	photoChunkSize = 1024 * 1024
	maxPhotoSize   = 20 * 1024 * 1024
	pinCookieTTL   = 12 * time.Hour
	downloadTTL    = 24 * time.Hour
)

const unlockHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>PIN required</title>
<style>body{font-family:system-ui,sans-serif;background:#0f172a;color:#e2e8f0;display:grid;place-items:center;min-height:100vh;margin:0}form{background:#1e293b;padding:2rem;border-radius:10px;display:grid;gap:1rem;min-width:260px}input,button{font:inherit;padding:.6rem;border-radius:6px;border:1px solid #475569;background:#0f172a;color:#e2e8f0}button{background:#2563eb;border-color:#2563eb;cursor:pointer}.error{color:#f87171}</style></head>
<body><form method="post" action="%s"><p>%s</p><input name="pin" type="password" inputmode="numeric" autocomplete="off" placeholder="PIN" required><button type="submit">Unlock</button></form></body></html>`

func (s *Server) streamHandler(c *gin.Context) {
	r := c.Request
	ctx := r.Context()
	now := s.now()

	messageID, ok := parsePositiveInt(c.Param("messageID"))
	if !ok {
		httpx.Error(c, s.log, http.StatusBadRequest, "invalid messageID", nil)
		return
	}
	token := strings.TrimSpace(c.Query("hash"))
	if token == "" {
		httpx.Error(c, s.log, http.StatusBadRequest, "missing hash param", nil)
		return
	}
	if !validTokenFormat(token, config.ValueOf.AllowLegacyLinks, config.ValueOf.HashLength) {
		httpx.Error(c, s.log, http.StatusBadRequest, "invalid hash", nil)
		return
	}

	legacy := false
	var link *links.Link
	if s.deps.Links != nil {
		resolved, err := s.deps.Links.Resolve(ctx, messageID, token)
		if err == nil {
			link = resolved
		} else {
			switch {
			case errors.Is(err, links.ErrNotFound), errors.Is(err, links.ErrInvalidToken):
				if errors.Is(err, links.ErrNotFound) && config.ValueOf.AllowLegacyLinks && isLegacyToken(token, config.ValueOf.HashLength) {
					legacy = true
				} else {
					httpx.Error(c, s.log, http.StatusNotFound, "link not found", err)
					return
				}
			case errors.Is(err, access.ErrUserBlocked):
				httpx.Error(c, s.log, http.StatusForbidden, "link owner is blocked", err)
				return
			case errors.Is(err, links.ErrRevoked):
				httpx.Error(c, s.log, http.StatusGone, "link revoked", err)
				return
			case errors.Is(err, links.ErrExpired):
				httpx.Error(c, s.log, http.StatusGone, "link expired", err)
				return
			default:
				httpx.Error(c, s.log, http.StatusInternalServerError, "could not load link", err)
				return
			}
		}
	} else if config.ValueOf.AllowLegacyLinks && isLegacyToken(token, config.ValueOf.HashLength) {
		legacy = true
	} else {
		httpx.Error(c, s.log, http.StatusNotFound, "link not found", nil)
		return
	}

	if link != nil {
		c.Set("fsb.link_id", link.ID)
		if link.OwnerID > 0 {
			c.Set("fsb.user_id", link.OwnerID)
		}
	}

	if link != nil && link.PinHash != "" {
		if !s.requirePIN(c, link, token, now) {
			return
		}
	}

	if s.deps.Provider == nil {
		httpx.Error(c, s.log, http.StatusServiceUnavailable, "stream source unavailable", nil)
		return
	}
	resource, err := s.deps.Provider.Open(ctx, messageID)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(strings.ToLower(err.Error()), "no healthy worker") {
			status = http.StatusServiceUnavailable
		}
		httpx.Error(c, s.log, status, "could not load file", err)
		return
	}
	if resource == nil || resource.File == nil {
		httpx.Error(c, s.log, http.StatusBadGateway, "could not load file", nil)
		return
	}
	file := resource.File
	if legacy {
		expected := utils.PackFile(messageID, file.FileName, file.FileSize, file.MimeType, file.ID)
		if !utils.CheckHash(token, expected) {
			httpx.Error(c, s.log, http.StatusNotFound, "link not found", nil)
			return
		}
	}

	cacheControl := "private, no-cache"
	if link != nil && (link.PinHash != "" || link.IsOneTime()) {
		cacheControl = "no-store"
	}
	etag := computeETag(file)
	lastModified := file.Date.UTC().Truncate(time.Second)
	if !file.Date.IsZero() {
		c.Header("Last-Modified", lastModified.Format(http.TimeFormat))
	}
	c.Header("ETag", etag)
	c.Header("Cache-Control", cacheControl)

	if ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}

	if file.IsPhoto {
		s.servePhoto(c, resource, file, link, cacheControl, now)
		return
	}

	if file.FileSize <= 0 {
		httpx.Error(c, s.log, http.StatusBadRequest, "file is empty", nil)
		return
	}

	rangeHeader := r.Header.Get("Range")
	if rangeHeader != "" {
		ifRange := strings.TrimSpace(r.Header.Get("If-Range"))
		if ifRange != "" && !ifRangeMatches(ifRange, etag, lastModified) {
			rangeHeader = ""
		}
	}
	start := int64(0)
	end := file.FileSize - 1
	status := http.StatusOK
	if rangeHeader != "" {
		ranges, err := range_parser.Parse(file.FileSize, rangeHeader)
		if err != nil || len(ranges) == 0 {
			httpx.Error(c, s.log, http.StatusBadRequest, "invalid range", err)
			return
		}
		start = ranges[0].Start
		end = ranges[0].End
		status = http.StatusPartialContent
	}
	if start < 0 || end < start || end >= file.FileSize {
		httpx.Error(c, s.log, http.StatusBadRequest, "invalid range", nil)
		return
	}
	contentLength := end - start + 1

	if r.Method == http.MethodHead {
		s.setFileHeaders(c, file, rangeHeader != "", start, end, contentLength, cacheControl)
		c.Status(status)
		return
	}

	ip := httpx.ClientIPFromContext(c)
	if s.deps.Streams != nil {
		if !s.deps.Streams.Acquire(ip) {
			if s.metrics != nil {
				s.metrics.RateLimitReject.Inc()
			}
			c.Header("Retry-After", "1")
			httpx.Error(c, s.log, http.StatusTooManyRequests, "too many active streams", nil)
			return
		}
		defer s.deps.Streams.Release(ip)
	}

	if !s.prepareDownload(c, link, contentLength, now) {
		return
	}
	// prepareDownload installs its own finalize defer through the context of this
	// closure. Use a local variable captured by a defer here.
	state, ok := c.Get("fsb.download_finalize")
	if !ok {
		return
	}
	finalize := state.(func(int64))
	sent := int64(0)
	defer func() { finalize(sent) }()

	pipe, err := resource.Stream(ctx, start, end)
	if err != nil {
		httpx.Error(c, s.log, http.StatusInternalServerError, "could not start stream", err)
		return
	}
	defer pipe.Close()

	s.setFileHeaders(c, file, rangeHeader != "", start, end, contentLength, cacheControl)
	c.Status(status)

	if r.Method == http.MethodHead {
		return
	}
	n, err := io.CopyN(c.Writer, pipe, contentLength)
	sent = n
	if n > 0 && s.metrics != nil {
		s.metrics.BytesSent.Add(float64(n))
	}
	if err != nil {
		if !utils.IsClientDisconnectError(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			s.log.Error("Stream copy failed", zap.Error(err))
		}
	}
}

func (s *Server) servePhoto(c *gin.Context, resource *FileResource, file *types.File, link *links.Link, cacheControl string, now time.Time) {
	r := c.Request
	ctx := r.Context()
	if r.Method != http.MethodHead {
		ip := httpx.ClientIPFromContext(c)
		if s.deps.Streams != nil {
			if !s.deps.Streams.Acquire(ip) {
				if s.metrics != nil {
					s.metrics.RateLimitReject.Inc()
				}
				c.Header("Retry-After", "1")
				httpx.Error(c, s.log, http.StatusTooManyRequests, "too many active streams", nil)
				return
			}
			defer s.deps.Streams.Release(ip)
		}
	}
	if resource.Photo == nil {
		httpx.Error(c, s.log, http.StatusBadGateway, "could not load photo", nil)
		return
	}
	data, err := resource.Photo(ctx)
	if err != nil {
		httpx.Error(c, s.log, http.StatusInternalServerError, "could not load photo", err)
		return
	}
	mimeType := file.MimeType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	disposition := "inline"
	if c.Query("d") == "true" {
		disposition = "attachment"
	}
	contentLength := int64(len(data))
	if r.Method == http.MethodHead {
		c.Header("Content-Type", mimeType)
		c.Header("Content-Disposition", contentDisposition(disposition, file.FileName))
		c.Header("Content-Length", strconv.FormatInt(contentLength, 10))
		c.Header("Cache-Control", cacheControl)
		c.Status(http.StatusOK)
		return
	}
	if !s.prepareDownload(c, link, contentLength, now) {
		return
	}
	state, ok := c.Get("fsb.download_finalize")
	if !ok {
		return
	}
	finalize := state.(func(int64))
	sent := int64(contentLength)
	defer func() { finalize(sent) }()
	c.Header("Content-Type", mimeType)
	c.Header("Content-Disposition", contentDisposition(disposition, file.FileName))
	c.Header("Content-Length", strconv.FormatInt(contentLength, 10))
	c.Header("Cache-Control", cacheControl)
	c.Status(http.StatusOK)
	n, err := c.Writer.Write(data)
	if n > 0 && s.metrics != nil {
		s.metrics.BytesSent.Add(float64(n))
	}
	if err != nil {
		s.log.Debug("Photo write failed", zap.Error(err))
	}
}

func (s *Server) setFileHeaders(c *gin.Context, file *types.File, partial bool, start, end, contentLength int64, cacheControl string) {
	mimeType := file.MimeType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	disposition := "inline"
	if c.Query("d") == "true" {
		disposition = "attachment"
	}
	c.Header("Accept-Ranges", "bytes")
	if partial {
		c.Header("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, file.FileSize))
	}
	c.Header("Content-Type", mimeType)
	c.Header("Content-Length", strconv.FormatInt(contentLength, 10))
	c.Header("Content-Disposition", contentDisposition(disposition, file.FileName))
	c.Header("Cache-Control", cacheControl)
}

func (s *Server) prepareDownload(c *gin.Context, link *links.Link, contentLength int64, now time.Time) bool {
	ctx := c.Request.Context()
	finish := func(int64) {}
	finalize := func(sent int64) {
		if link == nil {
			return
		}
		dbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if sent > 0 && s.deps.Links != nil {
			if err := s.deps.Links.RecordServed(dbCtx, link, c.GetString("fsb.download_session"), sent); err != nil {
				s.log.Warn("Record served bytes failed", zap.Int64("link_id", link.ID), zap.Error(err))
			}
		}
		if s.deps.Access != nil && link.OwnerID > 0 {
			if err := s.deps.Access.AddUsage(dbCtx, link.OwnerID, access.Day(now), 0, sent-contentLength); err != nil {
				s.log.Warn("Adjust byte usage failed", zap.Int64("user_id", link.OwnerID), zap.Error(err))
			}
		}
	}
	finish = finalize
	c.Set("fsb.download_finalize", finish)

	if link == nil {
		return true
	}
	owner := link.OwnerID
	day := access.Day(now)
	if s.deps.Access != nil && owner > 0 {
		if err := s.deps.Access.CheckQuota(ctx, owner, day, 0, contentLength); err != nil {
			switch {
			case errors.Is(err, access.ErrQuotaExceeded):
				c.Header("Retry-After", "60")
				httpx.Error(c, s.log, http.StatusTooManyRequests, "daily quota exceeded", err)
			case errors.Is(err, access.ErrUserBlocked):
				httpx.Error(c, s.log, http.StatusForbidden, "link owner is blocked", err)
			default:
				httpx.Error(c, s.log, http.StatusInternalServerError, "could not check quota", err)
			}
			return false
		}
	}

	token, fromCookie := s.downloadCookie(c, link.ID)
	if !fromCookie {
		var err error
		token, err = randomCookieToken()
		if err != nil {
			httpx.Error(c, s.log, http.StatusInternalServerError, "could not start download", err)
			return false
		}
	}
	sessionHash := auth.HashToken(token)
	created, err := s.deps.Links.StartDownload(ctx, link, sessionHash)
	if err != nil {
		switch {
		case errors.Is(err, links.ErrExhausted):
			httpx.Error(c, s.log, http.StatusGone, "link download limit reached", err)
		case errors.Is(err, links.ErrRevoked):
			httpx.Error(c, s.log, http.StatusGone, "link revoked", err)
		case errors.Is(err, links.ErrExpired):
			httpx.Error(c, s.log, http.StatusGone, "link expired", err)
		case errors.Is(err, access.ErrUserBlocked):
			httpx.Error(c, s.log, http.StatusForbidden, "link owner is blocked", err)
		default:
			httpx.Error(c, s.log, http.StatusInternalServerError, "could not start download", err)
		}
		return false
	}
	c.Set("fsb.download_session", sessionHash)
	if !fromCookie || created {
		s.setDownloadCookie(c, link.ID, token, now)
	}
	if s.deps.Access != nil && owner > 0 {
		if err := s.deps.Access.AddUsage(ctx, owner, day, 0, contentLength); err != nil {
			httpx.Error(c, s.log, http.StatusInternalServerError, "could not reserve quota", err)
			return false
		}
	}
	return true
}

func (s *Server) downloadCookie(c *gin.Context, linkID int64) (string, bool) {
	name := fmt.Sprintf("fsb_dl_%d", linkID)
	value, err := c.Cookie(name)
	if err != nil || value == "" {
		return "", false
	}
	token, sig, ok := strings.Cut(value, ".")
	if !ok || token == "" || sig == "" {
		return "", false
	}
	if !auth.VerifySignature(s.cookieKey, fmt.Sprintf("dl|%d|%s", linkID, token), sig) {
		return "", false
	}
	return token, true
}

func (s *Server) setDownloadCookie(c *gin.Context, linkID int64, token string, now time.Time) {
	sig := auth.Sign(s.cookieKey, fmt.Sprintf("dl|%d|%s", linkID, token))
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     fmt.Sprintf("fsb_dl_%d", linkID),
		Value:    token + "." + sig,
		Path:     fmt.Sprintf("/stream/%d", messageIDForCookie(c)),
		MaxAge:   int(downloadTTL.Seconds()),
		HttpOnly: true,
		Secure:   secureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	_ = now
}

func messageIDForCookie(c *gin.Context) int {
	if v, err := strconv.Atoi(c.Param("messageID")); err == nil && v > 0 {
		return v
	}
	return 0
}

func (s *Server) requirePIN(c *gin.Context, link *links.Link, token string, now time.Time) bool {
	ip := httpx.ClientIPFromContext(c)
	key := fmt.Sprintf("%s|%d", ip, link.ID)
	if pin := c.GetHeader("X-Link-Pin"); pin != "" {
		if ok, delay := s.pinLimiter.Allow("pin-header|" + key); !ok {
			c.Header("Retry-After", strconv.Itoa(max(1, int(delay.Seconds()))))
			httpx.Error(c, s.log, http.StatusTooManyRequests, "too many PIN attempts", nil)
			return false
		}
		if s.deps.Links != nil && s.deps.Links.CheckPIN(link, pin) {
			return true
		}
		httpx.Error(c, s.log, http.StatusForbidden, "invalid pin", links.ErrInvalidPin)
		return false
	}
	if s.pinCookieValid(c, link, now) {
		return true
	}
	if c.Request.Method == http.MethodPost {
		if ok, delay := s.pinLimiter.Allow("upgrade|" + key); !ok {
			c.Header("Retry-After", strconv.Itoa(max(1, int(delay.Seconds()))))
			httpx.Error(c, s.log, http.StatusTooManyRequests, "too many PIN attempts", nil)
			return false
		}
		pin := c.PostForm("pin")
		if pin == "" {
			httpx.Error(c, s.log, http.StatusBadRequest, "pin is required", nil)
			return false
		}
		if s.deps.Links == nil || !s.deps.Links.CheckPIN(link, pin) {
			writeUnlockPage(c, http.StatusForbidden, "Invalid PIN.", link.MessageID, token)
			return false
		}
		expires := now.Add(pinCookieTTL)
		signature := auth.Sign(s.cookieKey, fmt.Sprintf("pin|%d|%d|%s", link.ID, expires.Unix(), link.PinHash))
		http.SetCookie(c.Writer, &http.Cookie{
			Name:     fmt.Sprintf("fsb_pin_%d", link.ID),
			Value:    fmt.Sprintf("%d.%s", expires.Unix(), signature),
			Path:     fmt.Sprintf("/stream/%d", link.MessageID),
			MaxAge:   int(pinCookieTTL.Seconds()),
			HttpOnly: true,
			Secure:   secureCookies(),
			SameSite: http.SameSiteLaxMode,
		})
		target := fmt.Sprintf("/stream/%d?hash=%s", link.MessageID, url.QueryEscape(token))
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusSeeOther, target)
		return false
	}
	writeUnlockPage(c, http.StatusUnauthorized, "This link is protected by a PIN.", link.MessageID, token)
	return false
}

func (s *Server) pinCookieValid(c *gin.Context, link *links.Link, now time.Time) bool {
	value, err := c.Cookie(fmt.Sprintf("fsb_pin_%d", link.ID))
	if err != nil || value == "" {
		return false
	}
	expiresText, sig, ok := strings.Cut(value, ".")
	if !ok {
		return false
	}
	expires, err := strconv.ParseInt(expiresText, 10, 64)
	if err != nil || expires <= now.Unix() {
		return false
	}
	return auth.VerifySignature(s.cookieKey, fmt.Sprintf("pin|%d|%d|%s", link.ID, expires, link.PinHash), sig)
}

func writeUnlockPage(c *gin.Context, status int, message string, messageID int, token string) {
	action := fmt.Sprintf("/stream/%d?hash=%s", messageID, url.QueryEscape(token))
	body := fmt.Sprintf(unlockHTML, html.EscapeString(action), html.EscapeString(message))
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")
	c.Header("X-Frame-Options", "DENY")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(status, "text/html; charset=utf-8", []byte(body))
}

func contentDisposition(disposition, filename string) string {
	if filename == "" {
		return disposition
	}
	value := mime.FormatMediaType(disposition, map[string]string{"filename": filename})
	if value == "" {
		return disposition
	}
	return value
}

func downloadPhoto(ctx context.Context, client *gotgproto.Client, location tg.InputFileLocationClass) ([]byte, error) {
	var data bytes.Buffer
	for offset := int64(0); ; {
		res, err := client.API().UploadGetFile(ctx, &tg.UploadGetFileRequest{
			Location: location,
			Offset:   offset,
			Limit:    photoChunkSize,
		})
		if err != nil {
			return nil, err
		}
		result, ok := res.(*tg.UploadFile)
		if !ok {
			return nil, fmt.Errorf("unexpected photo response type %T", res)
		}
		chunk := result.GetBytes()
		if len(chunk) == 0 {
			break
		}
		data.Write(chunk)
		if data.Len() > maxPhotoSize {
			return nil, fmt.Errorf("photo is larger than %d bytes", maxPhotoSize)
		}
		offset += int64(len(chunk))
		if len(chunk) < photoChunkSize {
			break
		}
	}
	return data.Bytes(), nil
}

func computeETag(file *types.File) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", file.ID, file.FileSize, file.MimeType)))
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func ifNoneMatchMatches(header, etag string) bool {
	header = strings.TrimSpace(header)
	if header == "" {
		return false
	}
	if header == "*" {
		return true
	}
	for _, part := range strings.Split(header, ",") {
		value := strings.TrimSpace(part)
		value = strings.TrimPrefix(value, "W/")
		if value == etag {
			return true
		}
	}
	return false
}

func ifRangeMatches(value, etag string, lastModified time.Time) bool {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "W/")
	if value == etag {
		return true
	}
	if lastModified.IsZero() {
		return false
	}
	parsed, err := http.ParseTime(value)
	if err != nil {
		return false
	}
	return parsed.UTC().Equal(lastModified.UTC())
}

func validTokenFormat(token string, allowLegacy bool, hashLength int) bool {
	if len(token) == 32 && isLowerHex(token) {
		return true
	}
	if allowLegacy && hashLength > 0 && len(token) == hashLength && isLowerHex(token) {
		return true
	}
	return false
}

func isLegacyToken(token string, hashLength int) bool {
	return hashLength > 0 && len(token) == hashLength && isLowerHex(token)
}

func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// getStreamRoute is kept for existing package tests. The real handler lives on
// Server so tests can inject a fake file source.
func getStreamRoute(c *gin.Context) {
	if defaultServer != nil {
		defaultServer.streamHandler(c)
		return
	}
	if _, ok := parsePositiveInt(c.Param("messageID")); !ok {
		httpx.Error(c, nil, http.StatusBadRequest, "invalid messageID", nil)
		return
	}
	token := strings.TrimSpace(c.Query("hash"))
	if token == "" {
		httpx.Error(c, nil, http.StatusBadRequest, "missing hash param", nil)
		return
	}
	if !validTokenFormat(token, config.ValueOf.AllowLegacyLinks, config.ValueOf.HashLength) {
		httpx.Error(c, nil, http.StatusBadRequest, "invalid hash", nil)
		return
	}
	httpx.Error(c, nil, http.StatusNotFound, "link not found", nil)
}
