// Package runner executes sequential quota checks and strict 100%-only warmups
// with file locking, per-target check intervals, state persistence, and error isolation.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
	"github.com/SpIvanM/quota-wake/internal/provider"
)

// Action constants emitted per target evaluation.
const (
	ActionSkipDisabled        = "SKIP_DISABLED"
	ActionSkipInterval        = "SKIP_INTERVAL"
	ActionSkipActive          = "SKIP_ACTIVE"
	ActionSkipUnauthenticated = "SKIP_UNAUTHENTICATED"
	ActionWouldWarmup         = "WOULD_WARMUP"
	ActionWarmedUp            = "WARMED_UP"
	ActionError               = "ERROR"
)

// State persists last-check and last-warmup timestamps per target.
type State struct {
	Targets map[string]TargetState `json:"targets"`
}

// TargetState tracks execution history for one target.
type TargetState struct {
	LastCheckedAt  time.Time `json:"last_checked_at"`
	LastWarmupAt   time.Time `json:"last_warmup_at,omitempty"`
	LastAction     string    `json:"last_action"`
	LastRemaining  *float64  `json:"last_remaining,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	LastWarmupText string    `json:"last_warmup_text,omitempty"`
}

// Options configures a Run or Status invocation.
type Options struct {
	DryRun       bool
	Force        bool
	TargetFilter string
}

// EntryResult captures one target/group outcome in a run or status report.
type EntryResult struct {
	TargetID      string     `json:"target_id"`
	Provider      string     `json:"provider"`
	Group         string     `json:"group,omitempty"`
	Window        string     `json:"window,omitempty"`
	RemainingPct  *float64   `json:"remaining_pct,omitempty"`
	Action        string     `json:"action"`
	Model         string     `json:"model,omitempty"`
	Detail        string     `json:"detail,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	LastWarmupAt  *time.Time `json:"last_warmup_at,omitempty"`
}

// Report aggregates results from a Run or Status call.
type Report struct {
	StartedAt  time.Time     `json:"started_at"`
	FinishedAt time.Time     `json:"finished_at"`
	DryRun     bool          `json:"dry_run"`
	Entries    []EntryResult `json:"entries"`
	HasErrors  bool          `json:"has_errors"`
}

// Runner coordinates providers, lockfile, and state.json sequentially.
type Runner struct {
	Config    *config.Config
	Providers map[string]provider.Provider
	StatePath string
	LockPath  string
	Now       func() time.Time
}

// New constructs a Runner with default providers when providers map is nil.
func New(cfg *config.Config, statePath, lockPath string, providers map[string]provider.Provider) *Runner {
	if providers == nil {
		timeout := 45 * time.Second
		if cfg != nil {
			timeout = cfg.EffectiveTimeout()
		}
		providers = map[string]provider.Provider{
			config.ProviderAgy:   provider.NewAgyProvider(nil, timeout),
			config.ProviderCodex: provider.NewCodexProvider(nil, timeout),
		}
	}
	return &Runner{
		Config:    cfg,
		Providers: providers,
		StatePath: statePath,
		LockPath:  lockPath,
		Now:       func() time.Time { return time.Now().UTC() },
	}
}

// Run executes sequential checks and 100%-only warmups across matching targets.
func (r *Runner) Run(ctx context.Context, opts Options) (Report, error) {
	if r.Config == nil {
		return Report{}, errors.New("runner: nil config")
	}
	started := r.nowUTC()
	report := Report{
		StartedAt: started,
		DryRun:    opts.DryRun,
		Entries:   []EntryResult{},
	}

	if !opts.DryRun && r.LockPath != "" {
		lock := NewFileLock(r.LockPath, DefaultLockStaleAfter)
		lock.now = r.nowUTC
		unlock, err := lock.Acquire()
		if err != nil {
			return report, err
		}
		defer unlock()
	}

	state, err := LoadState(r.StatePath)
	if err != nil {
		return report, err
	}

	targets := r.selectTargets(opts.TargetFilter)
	if opts.TargetFilter != "" && len(targets) == 0 {
		return report, fmt.Errorf("runner: target %q not found in config", opts.TargetFilter)
	}

	for _, t := range targets {
		entries, tState, hadErr := r.processTarget(ctx, t, state.Targets[t.ID], opts, r.nowUTC())
		report.Entries = append(report.Entries, entries...)
		if hadErr {
			report.HasErrors = true
		}
		if !opts.DryRun && tState != nil {
			state.Targets[t.ID] = *tState
		}
	}

	if !opts.DryRun && r.StatePath != "" {
		if err := SaveState(r.StatePath, state); err != nil {
			return report, err
		}
	}

	report.FinishedAt = r.nowUTC()
	return report, nil
}

// Status runs read-only live quota checks without acquiring the write lock, mutating state, or warming up.
func (r *Runner) Status(ctx context.Context, targetFilter string) (Report, error) {
	if r.Config == nil {
		return Report{}, errors.New("runner: nil config")
	}
	started := r.nowUTC()
	report := Report{
		StartedAt: started,
		DryRun:    true,
		Entries:   []EntryResult{},
	}
	state, err := LoadState(r.StatePath)
	if err != nil {
		return report, err
	}
	targets := r.selectTargets(targetFilter)
	if targetFilter != "" && len(targets) == 0 {
		return report, fmt.Errorf("runner: target %q not found in config", targetFilter)
	}

	for _, t := range targets {
		prev := state.Targets[t.ID]
		entries, _, hadErr := r.processTarget(ctx, t, prev, Options{DryRun: true, Force: true}, r.nowUTC())
		for i := range entries {
			if !prev.LastCheckedAt.IsZero() {
				lc := prev.LastCheckedAt
				entries[i].LastCheckedAt = &lc
			}
			if !prev.LastWarmupAt.IsZero() {
				lw := prev.LastWarmupAt
				entries[i].LastWarmupAt = &lw
			}
		}
		report.Entries = append(report.Entries, entries...)
		if hadErr {
			report.HasErrors = true
		}
	}
	report.FinishedAt = r.nowUTC()
	return report, nil
}

func (r *Runner) processTarget(ctx context.Context, t config.TargetConfig, prev TargetState, opts Options, now time.Time) ([]EntryResult, *TargetState, bool) {
	if !t.Enabled {
		return []EntryResult{{
			TargetID: t.ID,
			Provider: t.Provider,
			Action:   ActionSkipDisabled,
			Detail:   "disabled in config",
		}}, nil, false
	}

	if !opts.Force && !prev.LastCheckedAt.IsZero() {
		interval := r.Config.EffectiveCheckInterval(t)
		elapsed := now.Sub(prev.LastCheckedAt)
		if elapsed >= 0 && elapsed < interval {
			remaining := (interval - elapsed).Round(time.Minute)
			return []EntryResult{{
				TargetID: t.ID,
				Provider: t.Provider,
				Action:   ActionSkipInterval,
				Detail:   fmt.Sprintf("next check in %s", remaining),
			}}, nil, false
		}
	}

	prov, ok := r.Providers[t.Provider]
	if !ok {
		st := TargetState{
			LastCheckedAt: now,
			LastWarmupAt:  prev.LastWarmupAt,
			LastAction:    ActionError,
			LastError:     fmt.Sprintf("unknown provider %q", t.Provider),
		}
		return []EntryResult{{
			TargetID: t.ID,
			Provider: t.Provider,
			Action:   ActionError,
			Detail:   st.LastError,
		}}, &st, true
	}

	status, err := prov.CheckQuota(ctx, t)
	if err != nil {
		st := TargetState{
			LastCheckedAt: now,
			LastWarmupAt:  prev.LastWarmupAt,
			LastAction:    ActionError,
			LastError:     err.Error(),
		}
		return []EntryResult{{
			TargetID: t.ID,
			Provider: t.Provider,
			Action:   ActionError,
			Detail:   err.Error(),
		}}, &st, true
	}

	if !status.Authenticated {
		detail := status.Error
		if detail == "" {
			detail = "not authenticated"
		}
		st := TargetState{
			LastCheckedAt: now,
			LastWarmupAt:  prev.LastWarmupAt,
			LastAction:    ActionSkipUnauthenticated,
			LastError:     detail,
		}
		return []EntryResult{{
			TargetID: t.ID,
			Provider: t.Provider,
			Action:   ActionSkipUnauthenticated,
			Detail:   detail,
		}}, &st, false
	}

	if len(status.Groups) == 0 {
		st := TargetState{
			LastCheckedAt: now,
			LastWarmupAt:  prev.LastWarmupAt,
			LastAction:    ActionSkipActive,
		}
		return []EntryResult{{
			TargetID: t.ID,
			Provider: t.Provider,
			Action:   ActionSkipActive,
			Detail:   "no quota groups reported",
		}}, &st, false
	}

	prompt := r.Config.EffectivePrompt(t)
	var entries []EntryResult
	hadErr := false
	lastAction := ActionSkipActive
	lastWarmupAt := prev.LastWarmupAt
	lastWarmupText := prev.LastWarmupText
	var lastErr string
	minPct := status.Groups[0].RemainingPct

	for _, g := range status.Groups {
		if g.RemainingPct < minPct {
			minPct = g.RemainingPct
		}
		pct := g.RemainingPct
		if !g.NeedsWarmup {
			detail := fmt.Sprintf("already active (%.1f%%)", pct)
			if g.Disabled {
				detail = "bucket disabled"
			}
			entries = append(entries, EntryResult{
				TargetID:     t.ID,
				Provider:     t.Provider,
				Group:        g.Name,
				Window:       g.Window,
				RemainingPct: &pct,
				Action:       ActionSkipActive,
				Detail:       detail,
			})
			continue
		}

		// Strict 100%-only warmup triggered here.
		if opts.DryRun {
			lastAction = ActionWouldWarmup
			entries = append(entries, EntryResult{
				TargetID:     t.ID,
				Provider:     t.Provider,
				Group:        g.Name,
				Window:       g.Window,
				RemainingPct: &pct,
				Action:       ActionWouldWarmup,
				Detail:       "100% remaining (dry-run)",
			})
			continue
		}

		res, wErr := prov.Warmup(ctx, t, g.Name, prompt)
		if wErr != nil {
			hadErr = true
			lastAction = ActionError
			lastErr = wErr.Error()
			entries = append(entries, EntryResult{
				TargetID:     t.ID,
				Provider:     t.Provider,
				Group:        g.Name,
				Window:       g.Window,
				RemainingPct: &pct,
				Action:       ActionError,
				Model:        res.Model,
				Detail:       wErr.Error(),
			})
			continue
		}

		lastAction = ActionWarmedUp
		lastWarmupAt = now
		lastWarmupText = res.Output
		detail := res.Output
		if res.Model != "" {
			detail = fmt.Sprintf("model=%s %s", res.Model, res.Output)
		}
		entries = append(entries, EntryResult{
			TargetID:     t.ID,
			Provider:     t.Provider,
			Group:        g.Name,
			Window:       g.Window,
			RemainingPct: &pct,
			Action:       ActionWarmedUp,
			Model:        res.Model,
			Detail:       strings.TrimSpace(detail),
		})
	}

	st := TargetState{
		LastCheckedAt:  now,
		LastWarmupAt:   lastWarmupAt,
		LastAction:     lastAction,
		LastRemaining:  &minPct,
		LastError:      lastErr,
		LastWarmupText: lastWarmupText,
	}
	return entries, &st, hadErr
}

func (r *Runner) selectTargets(filter string) []config.TargetConfig {
	if filter == "" {
		return r.Config.Targets
	}
	var out []config.TargetConfig
	for _, t := range r.Config.Targets {
		if t.ID == filter {
			out = append(out, t)
		}
	}
	return out
}

func (r *Runner) nowUTC() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// LoadState reads state.json; returns an empty State if the file does not exist.
func LoadState(path string) (*State, error) {
	st := &State{Targets: map[string]TargetState{}}
	if path == "" {
		return st, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return nil, fmt.Errorf("runner: read state %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("runner: parse state %s: %w", path, err)
	}
	if st.Targets == nil {
		st.Targets = map[string]TargetState{}
	}
	return st, nil
}

// SaveState atomically writes state.json with restrictive permissions (0600).
func SaveState(path string, st *State) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("runner: create state dir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("runner: marshal state: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".state-*.json.tmp")
	if err != nil {
		return fmt.Errorf("runner: create temp state: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("runner: chmod temp state: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("runner: write temp state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("runner: close temp state: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("runner: rename state to %s: %w", path, err)
	}
	cleanup = false
	return nil
}

// WriteTable renders report entries as an aligned human-readable table.
func WriteTable(w io.Writer, report Report) error {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "TARGET\tPROVIDER\tGROUP\tREMAINING\tACTION\tDETAIL"); err != nil {
		return err
	}
	for _, e := range report.Entries {
		rem := "-"
		if e.RemainingPct != nil {
			rem = fmt.Sprintf("%.1f%%", *e.RemainingPct)
		}
		grp := e.Group
		if grp == "" {
			grp = "-"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			e.TargetID, e.Provider, grp, rem, e.Action, e.Detail); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// WriteJSON renders report as indented JSON.
func WriteJSON(w io.Writer, report Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}
