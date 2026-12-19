package admin

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/auth"
	"EverythingSuckz/fsb/internal/links"
)

const (
	// CookieName is the admin session cookie name.
	CookieName = "fsb_admin"
	// DefaultSessionTTL is the admin session lifetime.
	DefaultSessionTTL = 12 * time.Hour
	// DefaultLoginCodeTTL is the one-time login code lifetime.
	DefaultLoginCodeTTL = 5 * time.Minute
)

// Options configures admin auth.
type Options struct {
	Enabled       bool
	APIToken      string
	SecureCookies bool
	Host          string
	LoginCodeTTL  time.Duration
	SessionTTL    time.Duration
	ActiveStreams func() int64
}

// Principal is an authenticated admin API caller.
type Principal struct {
	UserID    int64
	Role      access.Role
	CSRFToken string
	Bearer    bool
}

// Service implements admin login and session checks.
type Service struct {
	repo   Repository
	access *access.Manager
	links  *links.Manager
	opts   Options
	now    func() time.Time
}

// NewService creates an admin service.
func NewService(repo Repository, accessManager *access.Manager, linkManager *links.Manager, opts Options) *Service {
	if opts.LoginCodeTTL <= 0 {
		opts.LoginCodeTTL = DefaultLoginCodeTTL
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = DefaultSessionTTL
	}
	return &Service{
		repo:   repo,
		access: accessManager,
		links:  linkManager,
		opts:   opts,
		now:    func() time.Time { return time.Now().UTC() },
	}
}

// SetClock replaces the time source. Use it in tests.
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// Available reports whether admin features are enabled.
func (s *Service) Available() bool {
	return s != nil && s.opts.Enabled && s.access != nil && s.access.AdminAvailable()
}

// SecureCookies reports whether cookies must set Secure.
func (s *Service) SecureCookies() bool {
	if s.opts.SecureCookies {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(s.opts.Host)), "https://")
}

// Links returns the link manager.
func (s *Service) Links() *links.Manager { return s.links }

// Access returns the access manager.
func (s *Service) Access() *access.Manager { return s.access }

// Repo returns the admin repository.
func (s *Service) Repo() Repository { return s.repo }

// CreateLoginCode creates a one-time code for an admin or owner.
func (s *Service) CreateLoginCode(ctx context.Context, actorID, targetID int64) (string, time.Time, error) {
	if !s.Available() {
		return "", time.Time{}, ErrAdminDisabled
	}
	actor, err := s.access.Authorize(ctx, actorID)
	if err != nil {
		return "", time.Time{}, err
	}
	if !actor.Role.IsAdmin() {
		return "", time.Time{}, ErrForbidden
	}
	if targetID <= 0 {
		targetID = actorID
	}
	if targetID != actorID && !actor.Role.CanManageUsers() {
		return "", time.Time{}, ErrForbidden
	}
	target, err := s.access.Authorize(ctx, targetID)
	if err != nil {
		return "", time.Time{}, err
	}
	if !target.Role.IsAdmin() {
		return "", time.Time{}, ErrForbidden
	}
	code, err := auth.RandomHex(4)
	if err != nil {
		return "", time.Time{}, err
	}
	expires := s.now().Add(s.opts.LoginCodeTTL)
	if err := s.repo.CreateLoginCode(ctx, &LoginCode{
		CodeHash:  auth.HashToken(code),
		UserID:    target.TelegramID,
		Role:      target.Role,
		ExpiresAt: expires,
		CreatedAt: s.now(),
	}); err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// ExchangeLoginCode consumes a login code and creates a session.
func (s *Service) ExchangeLoginCode(ctx context.Context, code string) (string, *Principal, *access.User, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", nil, nil, ErrInvalidCode
	}
	now := s.now()
	stored, err := s.repo.ConsumeLoginCode(ctx, auth.HashToken(code), now)
	if err != nil {
		return "", nil, nil, err
	}
	user, err := s.access.Authorize(ctx, stored.UserID)
	if err != nil {
		if errors.Is(err, access.ErrUserBlocked) {
			return "", nil, nil, ErrForbidden
		}
		return "", nil, nil, err
	}
	if !user.Role.IsAdmin() {
		return "", nil, nil, ErrForbidden
	}
	token, err := auth.RandomToken(32)
	if err != nil {
		return "", nil, nil, err
	}
	csrf, err := auth.RandomToken(24)
	if err != nil {
		return "", nil, nil, err
	}
	if err := s.repo.CreateSession(ctx, &Session{
		SessionHash: auth.HashToken(token),
		UserID:      user.TelegramID,
		CSRFToken:   csrf,
		CreatedAt:   now,
		ExpiresAt:   now.Add(s.opts.SessionTTL),
	}); err != nil {
		return "", nil, nil, err
	}
	return token, &Principal{UserID: user.TelegramID, Role: user.Role, CSRFToken: csrf}, user, nil
}

// Authenticate checks an admin session token.
func (s *Service) Authenticate(ctx context.Context, token string) (*Principal, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrUnauthorized
	}
	session, err := s.repo.GetSession(ctx, auth.HashToken(token), s.now())
	if err != nil {
		return nil, err
	}
	user, err := s.access.Authorize(ctx, session.UserID)
	if err != nil {
		if errors.Is(err, access.ErrUserBlocked) {
			return nil, ErrForbidden
		}
		if errors.Is(err, access.ErrUserNotFound) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	if !user.Role.IsAdmin() {
		return nil, ErrForbidden
	}
	return &Principal{UserID: user.TelegramID, Role: user.Role, CSRFToken: session.CSRFToken}, nil
}

// AuthenticateBearer checks the configured admin API token.
func (s *Service) AuthenticateBearer(token string) bool {
	if s == nil || s.opts.APIToken == "" || token == "" {
		return false
	}
	if len(token) != len(s.opts.APIToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.opts.APIToken)) == 1
}

// Logout deletes a session token.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.repo.DeleteSession(ctx, auth.HashToken(token))
}

// Overview returns dashboard counters.
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	o, err := s.repo.Overview(ctx, access.Day(s.now()))
	if err != nil {
		return o, err
	}
	if s.opts.ActiveStreams != nil {
		o.ActiveStream = s.opts.ActiveStreams()
	}
	return o, nil
}

// CheckOrigin verifies a browser Origin against the request host.
func CheckOrigin(origin, host string) error {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return nil
	}
	origin = strings.TrimSuffix(origin, "/")
	expected := "http://" + host
	if origin != expected && origin != "https://"+host {
		return fmt.Errorf("%w: origin mismatch", ErrCSRF)
	}
	return nil
}
