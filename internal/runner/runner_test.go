package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
	"github.com/SpIvanM/quota-wake/internal/provider"
)

type fakeProvider struct {
	provType     string
	order        *[]string
	warmupCalls  *[]string
	checkResults map[string]provider.QuotaStatus
	checkErrs    map[string]error
	warmupErrs   map[string]error
}

func (f *fakeProvider) Type() string { return f.provType }

func (f *fakeProvider) CheckQuota(_ context.Context, t config.TargetConfig) (provider.QuotaStatus, error) {
	if f.order != nil {
		*f.order = append(*f.order, "check:"+t.ID)
	}
	if err := f.checkErrs[t.ID]; err != nil {
		return provider.QuotaStatus{}, err
	}
	return f.checkResults[t.ID], nil
}

func (f *fakeProvider) Warmup(_ context.Context, t config.TargetConfig, group, prompt string) (provider.WarmupResult, error) {
	if f.order != nil {
		*f.order = append(*f.order, "warmup:"+t.ID+":"+group)
	}
	if f.warmupCalls != nil {
		*f.warmupCalls = append(*f.warmupCalls, t.ID+"|"+group+"|"+prompt)
	}
	if err := f.warmupErrs[t.ID]; err != nil {
		return provider.WarmupResult{TargetID: t.ID, Provider: f.provType, Group: group, Error: err.Error()}, err
	}
	return provider.WarmupResult{TargetID: t.ID, Provider: f.provType, Group: group, Success: true, Output: "Hello!"}, nil
}

func TestRunnerSequentialErrorIsolationAndStrictWarmup(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	lockPath := filepath.Join(dir, "run.lock")
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	cfg := config.DefaultConfig([]config.TargetConfig{
		{ID: "t-disabled", Provider: config.ProviderAgy, Env: config.EnvLocal, Binary: "agy", Enabled: false},
		{ID: "t-err", Provider: config.ProviderAgy, Env: config.EnvLocal, Binary: "agy", Enabled: true},
		{ID: "t-active", Provider: config.ProviderAgy, Env: config.EnvLocal, Binary: "agy", Enabled: true},
		{ID: "t-full", Provider: config.ProviderAgy, Env: config.EnvLocal, Binary: "agy", Enabled: true},
	})

	var order, warmups []string
	agy := &fakeProvider{
		provType:    config.ProviderAgy,
		order:       &order,
		warmupCalls: &warmups,
		checkErrs: map[string]error{
			"t-err": errors.New("network timeout"),
		},
		checkResults: map[string]provider.QuotaStatus{
			"t-active": {
				TargetID:      "t-active",
				Provider:      config.ProviderAgy,
				Authenticated: true,
				Groups:        []provider.GroupStatus{{Name: "Gemini", Window: "weekly", RemainingPct: 99.0, NeedsWarmup: false}},
			},
			"t-full": {
				TargetID:      "t-full",
				Provider:      config.ProviderAgy,
				Authenticated: true,
				NeedsWarmup:   true,
				Groups:        []provider.GroupStatus{{Name: "Gemini", Window: "weekly", RemainingPct: 100.0, NeedsWarmup: true}},
			},
		},
	}

	r := New(cfg, statePath, lockPath, map[string]provider.Provider{config.ProviderAgy: agy})
	r.Now = func() time.Time { return now }

	report, err := r.Run(context.Background(), Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !report.HasErrors {
		t.Fatal("expected HasErrors=true because t-err failed")
	}

	wantOrder := []string{"check:t-err", "check:t-active", "check:t-full", "warmup:t-full:Gemini"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("unexpected execution order:\n got: %v\nwant: %v", order, wantOrder)
	}
	if len(warmups) != 1 || !strings.Contains(warmups[0], config.DefaultPrompt) {
		t.Fatalf("unexpected warmup calls: %v", warmups)
	}

	// Verify state.json saved and second immediate run skips due to check_interval.
	order = nil
	warmups = nil
	r.Now = func() time.Time { return now.Add(30 * time.Minute) }
	rep2, err := r.Run(context.Background(), Options{})
	if err != nil {
		t.Fatalf("Run 2: %v", err)
	}
	if len(order) != 0 || len(warmups) != 0 {
		t.Fatalf("expected interval skip with zero checks, got order=%v warmups=%v", order, warmups)
	}
	for _, e := range rep2.Entries {
		if e.TargetID != "t-disabled" && e.Action != ActionSkipInterval {
			t.Errorf("expected SKIP_INTERVAL for %s, got %s", e.TargetID, e.Action)
		}
	}

	// Force bypasses check_interval.
	order = nil
	_, err = r.Run(context.Background(), Options{Force: true, TargetFilter: "t-full"})
	if err != nil {
		t.Fatalf("Run force: %v", err)
	}
	if len(order) != 2 || order[0] != "check:t-full" {
		t.Fatalf("expected force to re-check t-full, got %v", order)
	}
}

func TestRunnerDryRunDoesNotInvokeWarmupOrWriteState(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	lockPath := filepath.Join(dir, "run.lock")

	cfg := config.DefaultConfig([]config.TargetConfig{
		{ID: "t-full", Provider: config.ProviderCodex, Env: config.EnvLocal, Binary: "codex", Enabled: true},
	})

	var warmups []string
	codex := &fakeProvider{
		provType:    config.ProviderCodex,
		warmupCalls: &warmups,
		checkResults: map[string]provider.QuotaStatus{
			"t-full": {
				TargetID:      "t-full",
				Provider:      config.ProviderCodex,
				Authenticated: true,
				NeedsWarmup:   true,
				Groups:        []provider.GroupStatus{{Name: "codex", Window: "weekly", RemainingPct: 100.0, NeedsWarmup: true}},
			},
		},
	}

	r := New(cfg, statePath, lockPath, map[string]provider.Provider{config.ProviderCodex: codex})
	report, err := r.Run(context.Background(), Options{DryRun: true})
	if err != nil {
		t.Fatalf("Run dry-run: %v", err)
	}
	if len(warmups) != 0 {
		t.Fatalf("dry-run must never invoke warmup, got %v", warmups)
	}
	if len(report.Entries) != 1 || report.Entries[0].Action != ActionWouldWarmup {
		t.Fatalf("expected WOULD_WARMUP, got %+v", report.Entries)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not create state.json, stat err=%v", err)
	}

	var tableBuf, jsonBuf bytes.Buffer
	if err := WriteTable(&tableBuf, report); err != nil {
		t.Fatalf("WriteTable: %v", err)
	}
	if !strings.Contains(tableBuf.String(), ActionWouldWarmup) {
		t.Errorf("table missing WOULD_WARMUP: %s", tableBuf.String())
	}
	if err := WriteJSON(&jsonBuf, report); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON report: %v", err)
	}
}

func TestFileLockPreventsOverlapAndReclaimsStale(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "run.lock")
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	l1 := NewFileLock(lockPath, 10*time.Minute)
	l1.now = func() time.Time { return now }
	unlock, err := l1.Acquire()
	if err != nil {
		t.Fatalf("Acquire 1: %v", err)
	}

	l2 := NewFileLock(lockPath, 10*time.Minute)
	l2.now = func() time.Time { return now.Add(2 * time.Minute) }
	if _, err := l2.Acquire(); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected ErrLocked, got %v", err)
	}

	// Simulate stale lock.
	l3 := NewFileLock(lockPath, 10*time.Minute)
	l3.now = func() time.Time { return now.Add(15 * time.Minute) }
	unlock3, err := l3.Acquire()
	if err != nil {
		t.Fatalf("expected stale lock reclaim, got %v", err)
	}
	unlock3()
	unlock()
}
