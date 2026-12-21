package service

import (
	"context"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
)

func (s *Service) ListUsers(ctx context.Context) ([]api.User, error) {
	rows, err := s.Repo.Q.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.User, 0, len(rows))
	for _, u := range rows {
		out = append(out, model.UserFromRow(u))
	}
	return out, nil
}

// CreateUser creates an account (admin).
func (s *Service) CreateUser(ctx context.Context, actor *model.Principal, req api.UserCreate) (api.User, error) {
	if !validRole(string(req.Role)) {
		return api.User{}, model.Unprocessable("invalid role")
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		return api.User{}, err
	}
	var out db.User
	err = s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		u, err := q.CreateUser(ctx, db.CreateUserParams{Username: req.Username, PasswordHash: hash, Role: db.UserRole(req.Role)})
		if err != nil {
			if isUniqueViolation(err) {
				return model.Conflict("username already exists")
			}
			return err
		}
		out = u
		return audit(ctx, q, actor, "user.create", u.Username, map[string]any{"role": u.Role})
	})
	if err != nil {
		return api.User{}, err
	}
	return model.UserFromRow(out), nil
}

func validRole(r string) bool { return r == string(model.RoleAdmin) || r == string(model.RoleViewer) }

var errLastAdmin = "cannot remove the last active admin"

// UpdateUser changes role, password or disabled. Password, role and disabled
// changes revoke the user's sessions.
func (s *Service) UpdateUser(ctx context.Context, actor *model.Principal, id int64, req api.UserUpdate) (api.User, error) {
	var out db.User
	var pw *string
	if req.Password != nil {
		h, err := HashPassword(*req.Password)
		if err != nil {
			return api.User{}, err
		}
		pw = &h
	}
	if req.Role != nil && !validRole(string(*req.Role)) {
		return api.User{}, model.Unprocessable("invalid role")
	}
	err := s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		admins, err := q.LockActiveAdmins(ctx)
		if err != nil {
			return err
		}
		cur, err := q.GetUserForUpdate(ctx, id)
		if err != nil {
			return repository.NotFound(err, "user")
		}
		isActiveAdmin := cur.Role == db.UserRoleAdmin && !cur.Disabled
		demote := req.Role != nil && *req.Role != api.Admin
		disable := req.Disabled != nil && *req.Disabled
		if isActiveAdmin && (demote || disable) && len(admins) <= 1 {
			return model.Conflict("%s", errLastAdmin)
		}
		p := db.UpdateUserParams{ID: id, PasswordHash: pw, Disabled: req.Disabled}
		if req.Role != nil {
			p.Role = db.NullUserRole{UserRole: db.UserRole(*req.Role), Valid: true}
		}
		u, err := q.UpdateUser(ctx, p)
		if err != nil {
			return err
		}
		out = u
		changes := map[string]any{}
		if req.Role != nil && *req.Role != api.Role(cur.Role) {
			changes["role"] = *req.Role
		}
		if req.Disabled != nil && *req.Disabled != cur.Disabled {
			changes["disabled"] = *req.Disabled
		}
		if pw != nil {
			changes["password"] = "changed"
		}
		if len(changes) > 0 {
			if err := q.DeleteUserSessions(ctx, id); err != nil {
				return err
			}
		}
		return audit(ctx, q, actor, "user.update", u.Username, changes)
	})
	if err != nil {
		return api.User{}, err
	}
	return model.UserFromRow(out), nil
}

// DeleteUser removes an account unless it is the last active admin.
func (s *Service) DeleteUser(ctx context.Context, actor *model.Principal, id int64) error {
	return s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		admins, err := q.LockActiveAdmins(ctx)
		if err != nil {
			return err
		}
		cur, err := q.GetUserForUpdate(ctx, id)
		if err != nil {
			return repository.NotFound(err, "user")
		}
		if cur.Role == db.UserRoleAdmin && !cur.Disabled && len(admins) <= 1 {
			return model.Conflict("%s", errLastAdmin)
		}
		if err := q.DeleteUser(ctx, id); err != nil {
			return err
		}
		return audit(ctx, q, actor, "user.delete", cur.Username, nil)
	})
}

// CreateUserCLI creates an account without an actor (command line).
func (s *Service) CreateUserCLI(ctx context.Context, username, password string, role model.Role) error {
	if len(password) < 10 {
		return model.Invalid("password must be at least 10 characters")
	}
	_, err := s.CreateUser(ctx, nil, api.UserCreate{Username: username, Password: password, Role: api.Role(role)})
	return err
}

func (s *Service) GetSettings(ctx context.Context) (api.Settings, error) {
	r, err := s.Repo.Q.GetSettings(ctx)
	if err != nil {
		return api.Settings{}, err
	}
	return model.SettingsFromRow(r), nil
}

func (s *Service) UpdateSettings(ctx context.Context, actor *model.Principal, in api.Settings) (api.Settings, error) {
	if in.WebhookUrl != nil {
		u := strings.TrimSpace(*in.WebhookUrl)
		if u == "" {
			in.WebhookUrl = nil
		} else {
			pu, err := url.Parse(u)
			if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
				return api.Settings{}, model.Unprocessable("webhook_url must be an http(s) URL")
			}
			in.WebhookUrl = &u
		}
	}
	var out db.Setting
	err := s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		r, err := q.UpdateSettings(ctx, db.UpdateSettingsParams{
			WebhookEnabled: in.WebhookEnabled, WebhookUrl: in.WebhookUrl,
			RetentionFeaturesDays: int32(in.RetentionFeaturesDays), RetentionEvidenceDays: int32(in.RetentionEvidenceDays),
			OfflineAfterSeconds: int32(in.OfflineAfterSeconds),
		})
		if err != nil {
			return err
		}
		out = r
		return audit(ctx, q, actor, "settings.update", "settings", map[string]any{
			"webhook_enabled": in.WebhookEnabled, "retention_features_days": in.RetentionFeaturesDays,
			"retention_evidence_days": in.RetentionEvidenceDays, "offline_after_seconds": in.OfflineAfterSeconds,
		})
	})
	if err != nil {
		return api.Settings{}, err
	}
	return model.SettingsFromRow(out), nil
}

func (s *Service) ListAuditLog(ctx context.Context, limit, offset int) (api.AuditPage, error) {
	rows, err := s.Repo.Q.ListAudit(ctx, db.ListAuditParams{Lim: int32(limit), Off: int32(offset)})
	if err != nil {
		return api.AuditPage{}, err
	}
	total, err := s.Repo.Q.CountAudit(ctx)
	if err != nil {
		return api.AuditPage{}, err
	}
	items := make([]api.AuditEntry, 0, len(rows))
	for _, r := range rows {
		e := api.AuditEntry{Id: r.ID, At: r.At, Username: r.Username, Action: r.Action, Target: r.Target}
		var d map[string]any
		if len(r.Details) > 0 && jsonUnmarshal(r.Details, &d) == nil {
			e.Details = &d
		}
		items = append(items, e)
	}
	return api.AuditPage{Items: items, Total: total}, nil
}
