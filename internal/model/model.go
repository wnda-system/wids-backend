// Package model holds domain types shared across layers.
package model

import "fmt"

// Kind classifies an error so the HTTP layer can pick a status code.
type Kind int

const (
	KindInternal Kind = iota
	KindNotFound
	KindInvalid       // 400
	KindUnprocessable // 422
	KindConflict
	KindUnauthorized
	KindForbidden
	KindTooMany
)

// Error is a client-facing error. Msg is safe to show.
type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func NotFound(format string, a ...any) error {
	return &Error{KindNotFound, fmt.Sprintf(format, a...)}
}
func Invalid(format string, a ...any) error {
	return &Error{KindInvalid, fmt.Sprintf(format, a...)}
}
func Unprocessable(format string, a ...any) error {
	return &Error{KindUnprocessable, fmt.Sprintf(format, a...)}
}
func Conflict(format string, a ...any) error {
	return &Error{KindConflict, fmt.Sprintf(format, a...)}
}
func Unauthorized(format string, a ...any) error {
	return &Error{KindUnauthorized, fmt.Sprintf(format, a...)}
}
func Forbidden(format string, a ...any) error {
	return &Error{KindForbidden, fmt.Sprintf(format, a...)}
}
func TooMany(format string, a ...any) error {
	return &Error{KindTooMany, fmt.Sprintf(format, a...)}
}

// Role of a dashboard user.
type Role string

const (
	RoleAdmin  Role = "admin"
	RoleViewer Role = "viewer"
)

// Principal is the authenticated dashboard user attached to a request.
type Principal struct {
	ID       int64
	Username string
	Role     Role
}

// DevicePrincipal is the authenticated capture device attached to a request.
type DevicePrincipal struct {
	ID   int64
	Name string
}

// Context keys (plain strings so gin.Context.Value finds them).
const (
	CtxUser   = "wids.user"
	CtxDevice = "wids.device"
)
