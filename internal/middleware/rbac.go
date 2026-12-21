package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/model"
)

var publicOps = set("login", "healthz", "readyz")
var deviceOps = set("ingestFeatures", "ingestAlerts", "ingestHeartbeat", "ingestStatus", "ingestTraining", "uploadChunk",
	"pollCapture", "reportCapture", "uploadCaptureFile")
var viewerOps = set("getMe", "logout", "getOverview", "getTimeseries", "listAlerts", "streamAlerts",
	"getAlert", "listAlertEvidence", "downloadBlob", "listAccessPoints", "listDevices", "getDevice",
	"getDeviceStatus", "getDeviceTraining")
var adminOps = set("setAlertStatus", "updateAccessPoint", "listUsers", "createUser", "updateUser",
	"deleteUser", "getSettings", "updateSettings", "listAuditLog", "listCaptures", "createCapture", "stopCapture",
	"startCaptureMark", "endCaptureMark", "deleteCaptureMark", "downloadCaptureFile")

func set(s ...string) map[string]bool {
	m := make(map[string]bool, len(s))
	for _, v := range s {
		m[v] = true
	}
	return m
}

// Authorize decides whether the caller may run op. Anything not listed is denied.
func Authorize(op string, user *model.Principal, dev *model.DevicePrincipal) error {
	switch {
	case publicOps[op]:
		return nil
	case deviceOps[op]:
		if dev == nil {
			return model.Unauthorized("authentication required")
		}
		return nil
	case viewerOps[op]:
		if user == nil {
			return model.Unauthorized("authentication required")
		}
		if user.Role == model.RoleViewer || user.Role == model.RoleAdmin {
			return nil
		}
	case adminOps[op]:
		if user == nil {
			return model.Unauthorized("authentication required")
		}
		if user.Role == model.RoleAdmin {
			return nil
		}
	}
	return model.Forbidden("not allowed")
}

// RBAC is the strict-server middleware that enforces Authorize per operationID.
func RBAC() api.StrictMiddlewareFunc {
	return func(next api.StrictHandlerFunc, operationID string) api.StrictHandlerFunc {
		return func(c *gin.Context, req any) (any, error) {
			if err := Authorize(lcFirst(operationID), User(c), Device(c)); err != nil {
				return nil, err
			}
			return next(c, req)
		}
	}
}

// The generated strict handler passes the Go method name ("GetMe"); the spec
// operationId is the same with a lower-case first letter ("getMe").
func lcFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
