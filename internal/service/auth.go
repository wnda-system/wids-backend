package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
)

// dummyHash is verified for unknown usernames so timing does not reveal them.
var dummyHash = func() string {
	h, err := HashPassword("wids-dummy-password")
	if err != nil {
		panic(err)
	}
	return h
}()

// NewToken returns 32 random bytes as base64url (cookie value) and the
// sha256 of the raw bytes (what the database stores).
func NewToken() (cookie string, hash []byte, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return
	}
	sum := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(raw), sum[:], nil
}

// HashCookie decodes a cookie value and returns the stored hash.
func HashCookie(cookie string) ([]byte, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cookie)
	if err != nil || len(raw) != 32 {
		return nil, false
	}
	sum := sha256.Sum256(raw)
	return sum[:], true
}

// Login verifies credentials and creates a session.
func (s *Service) Login(ctx context.Context, ip, username, password string) (cookie string, user db.User, expires time.Time, err error) {
	fail := func(reason string) error {
		_ = audit(ctx, s.Repo.Q, nil, "auth.login", username, map[string]any{"success": false, "reason": reason, "ip": ip})
		return model.Unauthorized("invalid username or password")
	}
	if !s.Limiter.Allow(ip + "|" + strings.ToLower(username)) {
		_ = audit(ctx, s.Repo.Q, nil, "auth.login", username, map[string]any{"success": false, "reason": "rate_limited", "ip": ip})
		return "", user, expires, model.TooMany("too many login attempts, try again later")
	}
	u, qerr := s.Repo.Q.GetUserByUsername(ctx, username)
	if errors.Is(qerr, pgx.ErrNoRows) {
		_, _ = VerifyPassword(password, dummyHash)
		return "", user, expires, fail("unknown_user")
	}
	if qerr != nil {
		return "", user, expires, qerr
	}
	ok, _ := VerifyPassword(password, u.PasswordHash)
	if !ok {
		return "", user, expires, fail("bad_password")
	}
	if u.Disabled {
		return "", user, expires, fail("disabled")
	}
	cookie, hash, err := NewToken()
	if err != nil {
		return "", user, expires, err
	}
	expires = time.Now().Add(s.Cfg.SessionTTL)
	err = s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		if err := q.CreateSession(ctx, db.CreateSessionParams{TokenHash: hash, UserID: u.ID, ExpiresAt: expires}); err != nil {
			return err
		}
		if err := q.TouchLastLogin(ctx, u.ID); err != nil {
			return err
		}
		return audit(ctx, q, &model.Principal{ID: u.ID, Username: u.Username, Role: model.Role(u.Role)},
			"auth.login", u.Username, map[string]any{"success": true, "ip": ip})
	})
	if err != nil {
		return "", user, expires, err
	}
	return cookie, u, expires, nil
}

// Logout deletes the session behind a cookie value.
func (s *Service) Logout(ctx context.Context, cookie string, actor *model.Principal) error {
	if h, ok := HashCookie(cookie); ok {
		if err := s.Repo.Q.DeleteSession(ctx, h); err != nil {
			return err
		}
	}
	return audit(ctx, s.Repo.Q, actor, "auth.logout", actor.Username, nil)
}

// AuthenticateSession resolves a cookie to a principal. Disabled users and
// expired sessions fail. Expiry slides when more than half the TTL has passed.
func (s *Service) AuthenticateSession(ctx context.Context, cookie string) (*model.Principal, error) {
	h, ok := HashCookie(cookie)
	if !ok {
		return nil, model.Unauthorized("authentication required")
	}
	row, err := s.Repo.Q.GetSessionUser(ctx, h)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, model.Unauthorized("authentication required")
	}
	if err != nil {
		return nil, err
	}
	if time.Until(row.ExpiresAt) < s.Cfg.SessionTTL/2 {
		_ = s.Repo.Q.SlideSession(ctx, db.SlideSessionParams{TokenHash: h, ExpiresAt: time.Now().Add(s.Cfg.SessionTTL)})
	}
	return &model.Principal{ID: row.ID, Username: row.Username, Role: model.Role(row.Role)}, nil
}

// AuthenticateDevice resolves an API key and updates last_seen.
func (s *Service) AuthenticateDevice(ctx context.Context, key string) (*model.DevicePrincipal, error) {
	if key == "" {
		return nil, model.Unauthorized("authentication required")
	}
	sum := sha256.Sum256([]byte(key))
	d, err := s.Repo.Q.GetActiveDeviceByKeyHash(ctx, sum[:])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, model.Unauthorized("authentication required")
	}
	if err != nil {
		return nil, err
	}
	_ = s.Repo.Q.TouchDevice(ctx, d.ID)
	return &model.DevicePrincipal{ID: d.ID, Name: d.Name}, nil
}

// NewDeviceKey returns a random API key (base64url) and its sha256.
func NewDeviceKey() (key string, hash []byte, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return
	}
	key = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(key))
	return key, sum[:], nil
}

// CreateDevice registers a device and returns its one-time API key.
func (s *Service) CreateDevice(ctx context.Context, name string) (id int64, key string, err error) {
	key, hash, err := NewDeviceKey()
	if err != nil {
		return 0, "", err
	}
	d, err := s.Repo.Q.CreateDevice(ctx, db.CreateDeviceParams{Name: name, KeyHash: hash})
	if err != nil {
		if isUniqueViolation(err) {
			return 0, "", model.Conflict("device name already exists")
		}
		return 0, "", err
	}
	return d.ID, key, nil
}
