// Package middleware has the Gin and strict-server middlewares: request
// logging, body limits, CSRF origin check, authentication and RBAC.
package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/problem"
)

// SessionCookie is the name of the session cookie.
const SessionCookie = "wids_session"

// DeviceHeader carries the device API key.
const DeviceHeader = "X-Device-Key"

// Body limits.
const (
	MaxJSONBody  = 4 << 20
	MaxChunkBody = 64 << 20
)

// Authenticator resolves credentials. service.Service implements it.
type Authenticator interface {
	AuthenticateSession(ctx context.Context, cookie string) (*model.Principal, error)
	AuthenticateDevice(ctx context.Context, key string) (*model.DevicePrincipal, error)
}

func abort(c *gin.Context, err error) {
	problem.WriteError(c.Writer, c.Request, err)
	c.Abort()
}

// RequestLog assigns a request id and logs every request.
func RequestLog(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		id := uuid.NewString()
		c.Header("X-Request-ID", id)
		c.Next()
		log.Info("request", "id", id, "method", c.Request.Method, "path", c.Request.URL.Path,
			"status", c.Writer.Status(), "dur_ms", time.Since(start).Milliseconds())
	}
}

// Recover turns panics into a generic 500 problem.
func Recover(log *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, rec any) {
		log.Error("panic", "recovered", rec, "path", c.Request.URL.Path)
		problem.Write(c.Writer, http.StatusInternalServerError, "", c.Request.URL.Path)
		c.Abort()
	})
}

// BodyLimit caps request bodies: 64 MiB for chunk uploads, 4 MiB elsewhere.
func BodyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := int64(MaxJSONBody)
		if IsChunkPath(c.Request.URL.Path) {
			limit = MaxChunkBody
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// IsChunkPath reports whether path is a device file upload:
// /ingest/chunks/{id} or /ingest/captures/{id}/file.
func IsChunkPath(p string) bool {
	return strings.Contains(p, "/ingest/chunks/") ||
		(strings.Contains(p, "/ingest/captures/") && strings.HasSuffix(p, "/file"))
}

// OriginCheck rejects non-GET/HEAD requests that are not device-key
// authenticated unless Origin equals the public origin. It runs inside the
// generated wrapper, after the wrapper has set the scheme scope keys, and
// therefore also covers /auth/login.
func OriginCheck(allowed []string) api.MiddlewareFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return
		}
		if _, device := c.Get(string(api.DeviceKeyScopes)); device {
			return
		}
		if !OriginAllowed(c.GetHeader("Origin"), allowed) {
			abort(c, model.Forbidden("origin not allowed"))
		}
	}
}

// Auth authenticates by the scheme the generated wrapper selected for the
// operation (api.SessionScopes or api.DeviceKeyScopes). Operations with
// neither are public.
func Auth(a Authenticator) api.MiddlewareFunc {
	return func(c *gin.Context) {
		if _, ok := c.Get(string(api.DeviceKeyScopes)); ok {
			d, err := a.AuthenticateDevice(c.Request.Context(), c.GetHeader(DeviceHeader))
			if err != nil {
				abort(c, err)
				return
			}
			c.Set(model.CtxDevice, d)
			return
		}
		if _, ok := c.Get(string(api.SessionScopes)); ok {
			cookie, err := c.Cookie(SessionCookie)
			if err != nil {
				abort(c, model.Unauthorized("authentication required"))
				return
			}
			u, err := a.AuthenticateSession(c.Request.Context(), cookie)
			if err != nil {
				abort(c, err)
				return
			}
			c.Set(model.CtxUser, u)
		}
	}
}

// User returns the session principal, if any.
func User(ctx context.Context) *model.Principal {
	u, _ := ctx.Value(model.CtxUser).(*model.Principal)
	return u
}

// Device returns the device principal, if any.
func Device(ctx context.Context) *model.DevicePrincipal {
	d, _ := ctx.Value(model.CtxDevice).(*model.DevicePrincipal)
	return d
}

// OriginAllowed reports whether the Origin header equals any allowed entry
// (compared after trimming spaces and trailing slashes).
func OriginAllowed(origin string, allowed []string) bool {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if origin == "" {
		return false
	}
	for _, a := range allowed {
		if origin == a {
			return true
		}
	}
	return false
}
