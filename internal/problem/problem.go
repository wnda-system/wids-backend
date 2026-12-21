// Package problem writes RFC 9457 Problem Details responses.
package problem

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/wnda-system/wids-backend/internal/model"
)

// ContentType is the media type of every error body.
const ContentType = "application/problem+json"

type body struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
}

// Status maps an error to an HTTP status and a client-safe detail.
// Unknown errors become 500 with no detail, so internals never leak.
func Status(err error) (int, string) {
	var e *model.Error
	if errors.As(err, &e) {
		switch e.Kind {
		case model.KindNotFound:
			return http.StatusNotFound, e.Msg
		case model.KindInvalid:
			return http.StatusBadRequest, e.Msg
		case model.KindUnprocessable:
			return http.StatusUnprocessableEntity, e.Msg
		case model.KindConflict:
			return http.StatusConflict, e.Msg
		case model.KindUnauthorized:
			return http.StatusUnauthorized, e.Msg
		case model.KindForbidden:
			return http.StatusForbidden, e.Msg
		case model.KindTooMany:
			return http.StatusTooManyRequests, e.Msg
		}
	}
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return http.StatusRequestEntityTooLarge, "request body too large"
	}
	return http.StatusInternalServerError, ""
}

// Write sends a problem+json response for status with the given detail.
func Write(w http.ResponseWriter, status int, detail, instance string) {
	b := body{Type: "about:blank", Title: http.StatusText(status), Status: status, Detail: detail, Instance: instance}
	w.Header().Set("Content-Type", ContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(b)
}

// WriteError maps err and writes it. Unexpected errors are logged, not returned.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	status, detail := Status(err)
	if status >= 500 {
		slog.Error("request failed", "err", err, "method", r.Method, "path", r.URL.Path)
	}
	Write(w, status, detail, r.URL.Path)
}
