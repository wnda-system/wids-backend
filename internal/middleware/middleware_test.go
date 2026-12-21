package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/model"
)

func TestOriginCheck(t *testing.T) {
	gin.SetMode(gin.TestMode)
	allowed := []string{"https://localhost", "https://192.168.1.50"}
	mk := func(device bool) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			if device {
				c.Set(string(api.DeviceKeyScopes), []string{})
			}
		}, gin.HandlerFunc(OriginCheck(allowed)))
		h := func(c *gin.Context) { c.Status(http.StatusNoContent) }
		r.GET("/x", h)
		r.POST("/x", h)
		return r
	}
	cases := []struct {
		name, method, origin string
		device               bool
		want                 int
	}{
		{"get without origin", "GET", "", false, 204},
		{"post missing origin", "POST", "", false, 403},
		{"post wrong origin", "POST", "https://evil.example", false, 403},
		{"post right origin", "POST", "https://localhost", false, 204},
		{"post second origin", "POST", "https://192.168.1.50", false, 204},
		{"post trailing slash", "POST", "https://localhost/", false, 204},
		{"post prefix trick", "POST", "https://localhost.evil.example", false, 403},
		{"device key needs no origin", "POST", "", true, 204},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, "/x", nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		mk(tc.device).ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s: got %d want %d", tc.name, w.Code, tc.want)
		}
	}
}

func TestAuthorize(t *testing.T) {
	viewer := &model.Principal{ID: 1, Role: model.RoleViewer}
	admin := &model.Principal{ID: 2, Role: model.RoleAdmin}
	dev := &model.DevicePrincipal{ID: 1}
	viewerOK := []string{"getMe", "logout", "getOverview", "getTimeseries", "listAlerts", "streamAlerts",
		"getAlert", "listAlertEvidence", "downloadBlob", "listAccessPoints", "listDevices", "getDevice",
		"getDeviceStatus", "getDeviceTraining"}
	adminOnly := []string{"setAlertStatus", "updateAccessPoint", "listUsers", "createUser", "updateUser",
		"deleteUser", "getSettings", "updateSettings", "listAuditLog", "listCaptures", "createCapture", "stopCapture",
		"startCaptureMark", "endCaptureMark", "deleteCaptureMark", "downloadCaptureFile"}
	for _, op := range viewerOK {
		if err := Authorize(op, viewer, nil); err != nil {
			t.Errorf("viewer denied %s", op)
		}
		if err := Authorize(op, admin, nil); err != nil {
			t.Errorf("admin denied %s", op)
		}
		if err := Authorize(op, nil, nil); err == nil {
			t.Errorf("anonymous allowed %s", op)
		}
		if err := Authorize(op, nil, dev); err == nil {
			t.Errorf("device allowed %s", op)
		}
	}
	for _, op := range adminOnly {
		if err := Authorize(op, viewer, nil); err == nil {
			t.Errorf("viewer allowed %s", op)
		}
		if err := Authorize(op, admin, nil); err != nil {
			t.Errorf("admin denied %s", op)
		}
	}
	for _, op := range []string{"ingestFeatures", "ingestAlerts", "ingestHeartbeat", "ingestStatus", "ingestTraining", "uploadChunk",
		"pollCapture", "reportCapture", "uploadCaptureFile"} {
		if err := Authorize(op, nil, dev); err != nil {
			t.Errorf("device denied %s", op)
		}
		if err := Authorize(op, admin, nil); err == nil {
			t.Errorf("admin allowed device op %s", op)
		}
	}
	for _, op := range []string{"login", "healthz", "readyz"} {
		if err := Authorize(op, nil, nil); err != nil {
			t.Errorf("public op %s denied", op)
		}
	}
	for _, op := range []string{"", "somethingNew", "GetMe"} {
		if err := Authorize(op, admin, dev); err == nil {
			t.Errorf("unknown op %q allowed", op)
		}
	}
}

func TestRBACStrictMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(model.CtxUser, &model.Principal{Role: model.RoleViewer})
	called := false
	next := func(*gin.Context, any) (any, error) { called = true; return nil, nil }
	h := RBAC()(next, "ListUsers")
	if _, err := h(c, nil); err == nil || called {
		t.Fatal("viewer reached admin handler")
	}
	if _, err := RBAC()(next, "ListAlerts")(c, nil); err != nil || !called {
		t.Fatal("viewer blocked from viewer op")
	}
	called = false
	if _, err := RBAC()(next, "UnknownOp")(c, nil); err == nil || called {
		t.Fatal("unknown op allowed")
	}
}
