package model

import (
	"encoding/json"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/gen/db"
)

func unmarshalMap[T any](raw json.RawMessage) map[string]T {
	m := map[string]T{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

func nz(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// AlertFromRow converts a database row to the API shape.
func AlertFromRow(r db.GetAlertRow) api.Alert {
	return api.Alert{
		Id:            r.ID,
		DeviceId:      r.DeviceID,
		DeviceName:    r.DeviceName,
		EdgeEventId:   r.EdgeEventID,
		Start:         r.StartTs,
		End:           r.EndTs,
		Seconds:       int(r.Seconds),
		Detector:      api.Detector(r.Detector),
		Types:         nz(r.Types),
		Confidence:    api.Confidence(r.Confidence),
		PeakScore:     r.PeakScore,
		Status:        api.AlertStatus(r.Status),
		Explain:       nz(r.Explain),
		Features:      unmarshalMap[float64](r.Features),
		Details:       unmarshalMap[any](r.Details),
		EvidenceCount: int(r.EvidenceCount),
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}

// AlertFromListRow converts a list row (same columns as GetAlertRow).
func AlertFromListRow(r db.ListAlertsRow) api.Alert { return AlertFromRow(db.GetAlertRow(r)) }

// BlobFromRow converts a blob row.
func BlobFromRow(b db.Blob) api.Blob {
	return api.Blob{
		Id: b.ID, Kind: api.BlobKind(b.Kind), AlertId: b.AlertID, DeviceId: b.DeviceID,
		ChunkId: b.ChunkID, Start: b.StartTs, End: b.EndTs, Size: b.Size, Sha256: b.Sha256,
		CreatedAt: b.CreatedAt, ExpiresAt: b.ExpiresAt,
	}
}

// UserFromRow converts a user row.
func UserFromRow(u db.User) api.User {
	return api.User{Id: u.ID, Username: u.Username, Role: api.Role(u.Role), Disabled: u.Disabled,
		CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt}
}

// SettingsFromRow converts the settings row.
func SettingsFromRow(s db.Setting) api.Settings {
	return api.Settings{
		WebhookEnabled: s.WebhookEnabled, WebhookUrl: s.WebhookUrl,
		RetentionFeaturesDays: int(s.RetentionFeaturesDays), RetentionEvidenceDays: int(s.RetentionEvidenceDays),
		OfflineAfterSeconds: int(s.OfflineAfterSeconds),
	}
}

// AccessPointFromRow converts an access point row.
func AccessPointFromRow(a db.AccessPoint) api.AccessPoint {
	var sig *float32
	if a.SignalDbm != nil {
		v := float32(*a.SignalDbm)
		sig = &v
	}
	var ch *int
	if a.Channel != nil {
		v := int(*a.Channel)
		ch = &v
	}
	return api.AccessPoint{
		Bssid: a.Bssid, Ssid: a.Ssid, Channel: ch, SignalDbm: sig,
		Classification: api.ApClassification(a.Classification), Note: a.Note,
		FirstSeen: a.FirstSeen, LastSeen: a.LastSeen, LastDeviceId: a.LastDeviceID,
	}
}

// DeviceAPI builds an API device. heartbeat is the stored JSON (may be empty).
func DeviceAPI(d db.Device, online bool) api.Device {
	out := api.Device{Id: d.ID, Name: d.Name, Online: online, LastSeen: d.LastSeen, CreatedAt: d.CreatedAt}
	if len(d.LastHeartbeat) > 0 {
		var hb api.Heartbeat
		if json.Unmarshal(d.LastHeartbeat, &hb) == nil {
			out.LastHeartbeat = &hb
		}
	}
	return out
}
