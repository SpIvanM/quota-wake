// Package provider defines the Provider interface and concrete implementations
// for checking quotas and triggering minimal warmups on agy and codex CLIs.
package provider

import (
	"context"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
)

// AgyFullQuotaThreshold enforces the strict 100% remaining rule for agy buckets.
const AgyFullQuotaThreshold = 0.99999

// GroupStatus represents the quota state of a single provider quota group/window.
type GroupStatus struct {
	Name         string     `json:"name"`
	Window       string     `json:"window,omitempty"`
	RemainingPct float64    `json:"remaining_pct"`
	Disabled     bool       `json:"disabled,omitempty"`
	ResetTime    *time.Time `json:"reset_time,omitempty"`
	NeedsWarmup  bool       `json:"needs_warmup"`
	Families     []string   `json:"-"`
}

// QuotaStatus is the normalized result of checking a target's quota.
type QuotaStatus struct {
	TargetID      string        `json:"target_id"`
	Provider      string        `json:"provider"`
	Authenticated bool          `json:"authenticated"`
	Groups        []GroupStatus `json:"groups,omitempty"`
	NeedsWarmup   bool          `json:"needs_warmup"`
	Source        string        `json:"source,omitempty"`
	Error         string        `json:"error,omitempty"`
	CheckedAt     time.Time     `json:"checked_at"`
}

// WarmupResult captures the outcome of a single warmup invocation.
type WarmupResult struct {
	TargetID string        `json:"target_id"`
	Provider string        `json:"provider"`
	Group    string        `json:"group,omitempty"`
	Model    string        `json:"model,omitempty"`
	Success  bool          `json:"success"`
	Output   string        `json:"output,omitempty"`
	Duration time.Duration `json:"duration"`
	Error    string        `json:"error,omitempty"`
}

// Provider checks quotas and performs minimal warmups for one CLI backend.
type Provider interface {
	Type() string
	CheckQuota(ctx context.Context, target config.TargetConfig) (QuotaStatus, error)
	Warmup(ctx context.Context, target config.TargetConfig, group string, prompt string) (WarmupResult, error)
}

// TruncateOutput trims whitespace and caps output length for safe display/storage.
func TruncateOutput(raw string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if len(raw) <= maxLen {
		return raw
	}
	return raw[:maxLen] + "..."
}
