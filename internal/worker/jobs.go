// Package worker defines the River jobs: webhook delivery, offline detection
// and retention.
package worker

// WebhookArgs asks the worker to POST an alert to the configured webhook.
type WebhookArgs struct {
	AlertID int64 `json:"alert_id"`
}

func (WebhookArgs) Kind() string { return "webhook" }

// OfflineCheckArgs triggers a scan for devices that stopped reporting and
// captures nobody is working on any more.
type OfflineCheckArgs struct{}

func (OfflineCheckArgs) Kind() string { return "offline_check" }

// RetentionArgs triggers deletion of expired data.
type RetentionArgs struct{}

func (RetentionArgs) Kind() string { return "retention" }
