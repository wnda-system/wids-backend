// Package handler implements the generated strict server interface. It maps
// between API types and service calls and holds no business rules.
package handler

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wnda-system/wids-backend/internal/config"
	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/middleware"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/service"
)

// Handler implements api.StrictServerInterface.
type Handler struct {
	Svc *service.Service
	Cfg config.Config
}

var _ api.StrictServerInterface = (*Handler)(nil)

func gc(ctx context.Context) *gin.Context {
	if c, ok := ctx.(*gin.Context); ok {
		return c
	}
	return nil
}

func actor(ctx context.Context) *model.Principal { return middleware.User(ctx) }

func (h *Handler) cookie(value string, expires time.Time, maxAge int) string {
	c := &http.Cookie{
		Name: middleware.SessionCookie, Value: value, Path: "/", HttpOnly: true,
		Secure: h.Cfg.CookieSecure, SameSite: http.SameSiteStrictMode, MaxAge: maxAge,
	}
	if maxAge >= 0 {
		c.Expires = expires
	}
	return c.String()
}

// ---------------------------------------------------------------- ingest

func (h *Handler) IngestFeatures(ctx context.Context, r api.IngestFeaturesRequestObject) (api.IngestFeaturesResponseObject, error) {
	n, err := h.Svc.IngestFeatures(ctx, middleware.Device(ctx), *r.Body)
	if err != nil {
		return nil, err
	}
	return api.IngestFeatures200JSONResponse{Accepted: n}, nil
}

func (h *Handler) IngestAlerts(ctx context.Context, r api.IngestAlertsRequestObject) (api.IngestAlertsResponseObject, error) {
	n, err := h.Svc.IngestAlerts(ctx, middleware.Device(ctx), *r.Body)
	if err != nil {
		return nil, err
	}
	return api.IngestAlerts200JSONResponse{Accepted: n}, nil
}

func (h *Handler) IngestHeartbeat(ctx context.Context, r api.IngestHeartbeatRequestObject) (api.IngestHeartbeatResponseObject, error) {
	t, err := h.Svc.IngestHeartbeat(ctx, middleware.Device(ctx), *r.Body)
	if err != nil {
		return nil, err
	}
	return api.IngestHeartbeat200JSONResponse{ServerTime: t}, nil
}

func (h *Handler) UploadChunk(ctx context.Context, r api.UploadChunkRequestObject) (api.UploadChunkResponseObject, error) {
	// The body is already capped at 64 MiB by middleware.BodyLimit (http.MaxBytesReader).
	b, err := h.Svc.UploadChunk(ctx, middleware.Device(ctx), r.ChunkId, r.Params, r.Body)
	if err != nil {
		return nil, err
	}
	return api.UploadChunk201JSONResponse(b), nil
}

// ------------------------------------------------------------------ auth

func (h *Handler) Login(ctx context.Context, r api.LoginRequestObject) (api.LoginResponseObject, error) {
	ip := ""
	if c := gc(ctx); c != nil {
		ip = c.ClientIP()
	}
	cookie, u, exp, err := h.Svc.Login(ctx, ip, r.Body.Username, r.Body.Password)
	if err != nil {
		return nil, err
	}
	sc := h.cookie(cookie, exp, int(time.Until(exp).Seconds()))
	return api.Login200JSONResponse{
		Body:    api.Me{Id: u.ID, Username: u.Username, Role: api.Role(u.Role)},
		Headers: api.Login200ResponseHeaders{SetCookie: &sc},
	}, nil
}

func (h *Handler) Logout(ctx context.Context, _ api.LogoutRequestObject) (api.LogoutResponseObject, error) {
	cookie := ""
	if c := gc(ctx); c != nil {
		cookie, _ = c.Cookie(middleware.SessionCookie)
	}
	if err := h.Svc.Logout(ctx, cookie, actor(ctx)); err != nil {
		return nil, err
	}
	sc := h.cookie("", time.Unix(0, 0), -1)
	return api.Logout204Response{Headers: api.Logout204ResponseHeaders{SetCookie: &sc}}, nil
}

func (h *Handler) GetMe(ctx context.Context, _ api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	u := actor(ctx)
	return api.GetMe200JSONResponse{Id: u.ID, Username: u.Username, Role: api.Role(u.Role)}, nil
}

// ------------------------------------------------------------- dashboard

func (h *Handler) GetOverview(ctx context.Context, _ api.GetOverviewRequestObject) (api.GetOverviewResponseObject, error) {
	o, err := h.Svc.Overview(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetOverview200JSONResponse(o), nil
}

func (h *Handler) GetTimeseries(ctx context.Context, r api.GetTimeseriesRequestObject) (api.GetTimeseriesResponseObject, error) {
	t, err := h.Svc.Timeseries(ctx, r.Params)
	if err != nil {
		return nil, err
	}
	return api.GetTimeseries200JSONResponse(t), nil
}

func (h *Handler) ListAlerts(ctx context.Context, r api.ListAlertsRequestObject) (api.ListAlertsResponseObject, error) {
	p, err := h.Svc.ListAlerts(ctx, r.Params)
	if err != nil {
		return nil, err
	}
	return api.ListAlerts200JSONResponse(p), nil
}

func (h *Handler) StreamAlerts(ctx context.Context, _ api.StreamAlertsRequestObject) (api.StreamAlertsResponseObject, error) {
	c := gc(ctx)
	if c == nil || h.Svc.Hub == nil {
		return nil, fmt.Errorf("sse unavailable")
	}
	sub := h.Svc.Hub.Subscribe()
	return sseResponse{
		ctx: c.Request.Context(), events: sub.C, ping: SSEPingInterval,
		done: func() { h.Svc.Hub.Unsubscribe(sub) },
	}, nil
}

func (h *Handler) GetAlert(ctx context.Context, r api.GetAlertRequestObject) (api.GetAlertResponseObject, error) {
	a, err := h.Svc.GetAlert(ctx, r.AlertId)
	if err != nil {
		return nil, err
	}
	return api.GetAlert200JSONResponse(a), nil
}

func (h *Handler) SetAlertStatus(ctx context.Context, r api.SetAlertStatusRequestObject) (api.SetAlertStatusResponseObject, error) {
	a, err := h.Svc.SetAlertStatus(ctx, actor(ctx), r.AlertId, *r.Body)
	if err != nil {
		return nil, err
	}
	return api.SetAlertStatus200JSONResponse(a), nil
}

func (h *Handler) ListAlertEvidence(ctx context.Context, r api.ListAlertEvidenceRequestObject) (api.ListAlertEvidenceResponseObject, error) {
	b, err := h.Svc.ListAlertEvidence(ctx, r.AlertId)
	if err != nil {
		return nil, err
	}
	return api.ListAlertEvidence200JSONResponse(b), nil
}

func (h *Handler) DownloadBlob(ctx context.Context, r api.DownloadBlobRequestObject) (api.DownloadBlobResponseObject, error) {
	rc, size, name, err := h.Svc.OpenBlob(ctx, r.BlobId)
	if err != nil {
		return nil, err
	}
	cd := fmt.Sprintf(`attachment; filename="%s"`, name)
	return api.DownloadBlob200ApplicationgzipResponse{
		Body: rc, ContentLength: size, Headers: api.DownloadBlob200ResponseHeaders{ContentDisposition: &cd},
	}, nil
}

func (h *Handler) ListAccessPoints(ctx context.Context, r api.ListAccessPointsRequestObject) (api.ListAccessPointsResponseObject, error) {
	a, err := h.Svc.ListAccessPoints(ctx, r.Params)
	if err != nil {
		return nil, err
	}
	return api.ListAccessPoints200JSONResponse(a), nil
}

func (h *Handler) UpdateAccessPoint(ctx context.Context, r api.UpdateAccessPointRequestObject) (api.UpdateAccessPointResponseObject, error) {
	a, err := h.Svc.UpdateAccessPoint(ctx, actor(ctx), r.Bssid, *r.Body)
	if err != nil {
		return nil, err
	}
	return api.UpdateAccessPoint200JSONResponse(a), nil
}

func (h *Handler) ListDevices(ctx context.Context, _ api.ListDevicesRequestObject) (api.ListDevicesResponseObject, error) {
	d, err := h.Svc.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	return api.ListDevices200JSONResponse(d), nil
}

func (h *Handler) GetDevice(ctx context.Context, r api.GetDeviceRequestObject) (api.GetDeviceResponseObject, error) {
	d, err := h.Svc.GetDevice(ctx, r.DeviceId)
	if err != nil {
		return nil, err
	}
	return api.GetDevice200JSONResponse(d), nil
}

// ----------------------------------------------------------------- admin

func (h *Handler) ListUsers(ctx context.Context, _ api.ListUsersRequestObject) (api.ListUsersResponseObject, error) {
	u, err := h.Svc.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	return api.ListUsers200JSONResponse(u), nil
}

func (h *Handler) CreateUser(ctx context.Context, r api.CreateUserRequestObject) (api.CreateUserResponseObject, error) {
	u, err := h.Svc.CreateUser(ctx, actor(ctx), *r.Body)
	if err != nil {
		return nil, err
	}
	return api.CreateUser201JSONResponse(u), nil
}

func (h *Handler) UpdateUser(ctx context.Context, r api.UpdateUserRequestObject) (api.UpdateUserResponseObject, error) {
	u, err := h.Svc.UpdateUser(ctx, actor(ctx), r.UserId, *r.Body)
	if err != nil {
		return nil, err
	}
	return api.UpdateUser200JSONResponse(u), nil
}

func (h *Handler) DeleteUser(ctx context.Context, r api.DeleteUserRequestObject) (api.DeleteUserResponseObject, error) {
	if err := h.Svc.DeleteUser(ctx, actor(ctx), r.UserId); err != nil {
		return nil, err
	}
	return api.DeleteUser204Response{}, nil
}

func (h *Handler) GetSettings(ctx context.Context, _ api.GetSettingsRequestObject) (api.GetSettingsResponseObject, error) {
	s, err := h.Svc.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetSettings200JSONResponse(s), nil
}

func (h *Handler) UpdateSettings(ctx context.Context, r api.UpdateSettingsRequestObject) (api.UpdateSettingsResponseObject, error) {
	s, err := h.Svc.UpdateSettings(ctx, actor(ctx), *r.Body)
	if err != nil {
		return nil, err
	}
	return api.UpdateSettings200JSONResponse(s), nil
}

func (h *Handler) ListAuditLog(ctx context.Context, r api.ListAuditLogRequestObject) (api.ListAuditLogResponseObject, error) {
	limit, offset := 50, 0
	if r.Params.Limit != nil {
		limit = min(max(*r.Params.Limit, 1), 200)
	}
	if r.Params.Offset != nil && *r.Params.Offset > 0 {
		offset = *r.Params.Offset
	}
	p, err := h.Svc.ListAuditLog(ctx, limit, offset)
	if err != nil {
		return nil, err
	}
	return api.ListAuditLog200JSONResponse(p), nil
}

// ---------------------------------------------------------------- system

func (h *Handler) Healthz(context.Context, api.HealthzRequestObject) (api.HealthzResponseObject, error) {
	return api.Healthz200Response{}, nil
}

func (h *Handler) Readyz(ctx context.Context, _ api.ReadyzRequestObject) (api.ReadyzResponseObject, error) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := h.Svc.Ready(cctx); err != nil {
		return api.Readyz503Response{}, nil
	}
	return api.Readyz200Response{}, nil
}
