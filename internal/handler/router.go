package handler

import (
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-gonic/gin"
	ginmw "github.com/oapi-codegen/gin-middleware"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/middleware"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/problem"
)

// NewRouter wires Gin, the OpenAPI request validator, the auth middlewares and
// the strict handler. auth is normally the *service.Service.
func NewRouter(h *Handler, auth middleware.Authenticator, log *slog.Logger) (*gin.Engine, error) {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.ContextWithFallback = true // so *gin.Context cancels with the request
	r.Use(middleware.Recover(log), middleware.RequestLog(log), middleware.BodyLimit())

	spec, err := api.GetSwagger()
	if err != nil {
		return nil, err
	}
	validator := ginmw.OapiRequestValidatorWithOptions(spec, &ginmw.Options{
		SilenceServersWarning: true,
		Options:               openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		ErrorHandler: func(c *gin.Context, message string, status int) {
			problem.Write(c.Writer, status, message, c.Request.URL.Path)
		},
	})

	g := r.Group("/api/v1")
	// The chunk body is a raw stream of up to 64 MiB; do not let the validator
	// buffer it. Its parameters are validated by hand.
	g.Use(func(c *gin.Context) {
		if c.Request.Method == http.MethodPut && middleware.IsChunkPath(c.Request.URL.Path) {
			if strings.Contains(c.Request.URL.Path, "/ingest/captures/") {
				return // path and hash are checked by the wrapper and the service
			}
			if err := ValidateChunkParams(c); err != nil {
				problem.WriteError(c.Writer, c.Request, err)
				c.Abort()
			}
			return
		}
		validator(c)
	})

	strict := api.NewStrictHandlerWithOptions(h, []api.StrictMiddlewareFunc{middleware.RBAC()}, api.StrictGinServerOptions{
		RequestErrorHandlerFunc: func(c *gin.Context, err error) {
			problem.Write(c.Writer, http.StatusBadRequest, "invalid request", c.Request.URL.Path)
		},
		HandlerErrorFunc:         func(c *gin.Context, err error) { problem.WriteError(c.Writer, c.Request, err) },
		ResponseErrorHandlerFunc: func(c *gin.Context, err error) { problem.WriteError(c.Writer, c.Request, err) },
	})
	api.RegisterHandlersWithOptions(g, strict, api.GinServerOptions{
		Middlewares: []api.MiddlewareFunc{middleware.OriginCheck(h.Cfg.Origins()), middleware.Auth(auth)},
		ErrorHandler: func(c *gin.Context, err error, status int) {
			problem.Write(c.Writer, status, "invalid request parameters", c.Request.URL.Path)
		},
	})
	r.NoRoute(func(c *gin.Context) { problem.Write(c.Writer, http.StatusNotFound, "", c.Request.URL.Path) })
	return r, nil
}

var shaHeaderRe = regexp.MustCompile(`^[a-f0-9]{64}$`)
var chunkIDRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// ValidateChunkID enforces the contract pattern and rejects "..".
func ValidateChunkID(id string) error {
	if !chunkIDRe.MatchString(id) || strings.Contains(id, "..") {
		return model.Invalid("invalid chunkId")
	}
	return nil
}

// ValidateChunkParams checks what the OpenAPI validator would have checked for
// PUT /ingest/chunks/{chunkId}, except the body.
func ValidateChunkParams(c *gin.Context) error {
	p := c.Request.URL.Path
	if err := ValidateChunkID(p[strings.LastIndex(p, "/")+1:]); err != nil {
		return err
	}
	if v := c.Request.URL.Query().Get("alert_event_id"); v == "" || len(v) > 128 {
		return model.Invalid("invalid alert_event_id")
	}
	if !shaHeaderRe.MatchString(c.GetHeader("X-Content-SHA256")) {
		return model.Invalid("invalid X-Content-SHA256")
	}
	return nil
}
