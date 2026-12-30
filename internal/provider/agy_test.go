package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
)

type recordedCall struct {
	name string
	args []string
	env  []string
	dir  string
}

type mockRunner struct {
	calls   []recordedCall
	handler func(name string, args []string, env []string) ([]byte, []byte, error)
}

func (m *mockRunner) Run(_ context.Context, name string, args []string, env []string) ([]byte, []byte, error) {
	m.calls = append(m.calls, recordedCall{
		name: name,
		args: append([]string(nil), args...),
		env:  append([]string(nil), env...),
	})
	return m.handler(name, args, env)
}

func (m *mockRunner) RunSpec(_ context.Context, spec CmdSpec) ([]byte, []byte, error) {
	m.calls = append(m.calls, recordedCall{
		name: spec.Name,
		args: append([]string(nil), spec.Args...),
		env:  append([]string(nil), spec.Env...),
		dir:  spec.Dir,
	})
	return m.handler(spec.Name, spec.Args, spec.Env)
}

func TestAgyCheckQuotaCases(t *testing.T) {
	fixedNow := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)

	tests := []struct {
		name           string
		payload        string
		wantWarmup     bool
		wantGroupNeeds []bool
		wantAuth       bool
		wantErr        bool
	}{
		{
			name: "100 percent weekly triggers warmup",
			payload: `{
				"status": "SUCCESS",
				"command": {"name": "usage", "data": {"groups": [{
					"name": "Gemini Models",
					"description": "Models within this group: Gemini 4 Neon, Gemini 4 Hydrogen",
					"buckets": [
						{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 1.0, "reset_time": "2026-12-29T00:00:00Z"},
						{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.5}
					]
				}]}}
			}`,
			wantWarmup:     true,
			wantGroupNeeds: []bool{true},
			wantAuth:       true,
		},
		{
			name: "99.999 percent threshold triggers warmup",
			payload: `{
				"groups": [{
					"name": "G",
					"buckets": [{"id": "w", "window": "weekly", "remaining_fraction": 0.99999}]
				}]
			}`,
			wantWarmup:     true,
			wantGroupNeeds: []bool{true},
			wantAuth:       true,
		},
		{
			name: "99.959 percent after cheap warmup does NOT trigger warmup",
			payload: `{
				"groups": [{
					"name": "G",
					"buckets": [{"id": "w", "window": "weekly", "remaining_fraction": 0.99959}]
				}]
			}`,
			wantWarmup:     false,
			wantGroupNeeds: []bool{false},
			wantAuth:       true,
		},
		{
			name: "99 percent does NOT trigger warmup",
			payload: `{
				"groups": [{
					"name": "G",
					"buckets": [{"id": "w", "window": "weekly", "remaining_fraction": 0.99}]
				}]
			}`,
			wantWarmup:     false,
			wantGroupNeeds: []bool{false},
			wantAuth:       true,
		},
		{
			name: "0 percent does NOT trigger warmup",
			payload: `{
				"groups": [{
					"name": "G",
					"buckets": [{"id": "w", "window": "weekly", "remaining_fraction": 0}]
				}]
			}`,
			wantWarmup:     false,
			wantGroupNeeds: []bool{false},
			wantAuth:       true,
		},
		{
			name: "disabled bucket with remaining 1.0 does NOT trigger warmup",
			payload: `{
				"groups": [{
					"name": "Claude",
					"buckets": [{"id": "3p-weekly", "window": "weekly", "disabled": true, "remaining_fraction": 1.0}]
				}]
			}`,
			wantWarmup:     false,
			wantGroupNeeds: []bool{false},
			wantAuth:       true,
		},
		{
			name: "multi-group only 100 percent active group triggers warmup",
			payload: `{
				"data": {"groups": [
					{
						"name": "Gemini Models",
						"description": "Models within this group: Gemini 4 Neon, Gemini 4 Hydrogen",
						"buckets": [
							{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.84},
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 1.0}
						]
					},
					{
						"name": "Claude and GPT models",
						"description": "Models within this group: Claude Opus 5.5, Claude Sonnet 5.5",
						"buckets": [
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 1.0},
							{"id": "3p-5h", "window": "5h", "disabled": true, "remaining_fraction": 1.0}
						]
					}
				]}
			}`,
			wantWarmup:     true,
			wantGroupNeeds: []bool{false, true},
			wantAuth:       true,
		},
		{
			name: "fallback to primary bucket when no weekly bucket exists",
			payload: `{
				"groups": [{
					"name": "PrimaryOnly",
					"buckets": [{"id": "main", "window": "daily", "remaining_fraction": 1.0}]
				}]
			}`,
			wantWarmup:     true,
			wantGroupNeeds: []bool{true},
			wantAuth:       true,
		},
		{
			name:    "invalid json returns error",
			payload: `{broken`,
			wantErr: true,
		},
		{
			name:    "status ERROR returns error",
			payload: `{"status":"ERROR","groups":[]}`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mr := &mockRunner{
				handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
					return []byte(tc.payload), nil, nil
				},
			}
			p := NewAgyProvider(mr, 45*time.Second)
			p.Now = func() time.Time { return fixedNow }

			target := config.TargetConfig{
				ID:       "agy-0",
				Provider: config.ProviderAgy,
				Env:      config.EnvLocal,
				Binary:   "/home/ivanm/.local/bin/agy-0",
			}
			status, err := p.CheckQuota(context.Background(), target)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("CheckQuota: %v", err)
			}
			if status.Authenticated != tc.wantAuth {
				t.Fatalf("Authenticated = %v, want %v", status.Authenticated, tc.wantAuth)
			}
			if status.NeedsWarmup != tc.wantWarmup {
				t.Fatalf("NeedsWarmup = %v, want %v (groups=%+v)", status.NeedsWarmup, tc.wantWarmup, status.Groups)
			}
			if len(status.Groups) != len(tc.wantGroupNeeds) {
				t.Fatalf("got %d groups, want %d", len(status.Groups), len(tc.wantGroupNeeds))
			}
			for i, want := range tc.wantGroupNeeds {
				if status.Groups[i].NeedsWarmup != want {
					t.Errorf("group[%d] (%s) NeedsWarmup = %v, want %v", i, status.Groups[i].Name, status.Groups[i].NeedsWarmup, want)
				}
			}
		})
	}
}

func TestAgyUnauthenticated(t *testing.T) {
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			return nil, []byte("Error: not authenticated. Please sign in."), errors.New("exit status 1")
		},
	}
	p := NewAgyProvider(mr, 45*time.Second)
	status, err := p.CheckQuota(context.Background(), config.TargetConfig{
		ID:       "agy-unauth",
		Provider: config.ProviderAgy,
		Env:      config.EnvLocal,
		Binary:   "agy",
	})
	if err != nil {
		t.Fatalf("expected clean unauth status without error, got %v", err)
	}
	if status.Authenticated || status.NeedsWarmup {
		t.Fatalf("unexpected status: %+v", status)
	}
}

func TestAgyWarmupModelSelectionAndSudoEnv(t *testing.T) {
	mr := &mockRunner{
		handler: func(_ string, args []string, _ []string) ([]byte, []byte, error) {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "models --json") {
				return []byte(`{"models":[{"slug":"gemini-4-neon-high","display_name":"Gemini 4 Neon (High)"},{"slug":"claude-sonnet-5-5-low","display_name":"Claude Sonnet 5.5 (Low)"}]}`), nil, nil
			}
			if strings.Contains(joined, "usage --json") {
				return []byte(`{"groups":[{"name":"Claude and GPT models","description":"Models within this group: Claude Opus 5.5, Claude Sonnet 5.5","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":1.0}]}]}`), nil, nil
			}
			return []byte("Hello!"), nil, nil
		},
	}

	p := NewAgyProvider(mr, 45*time.Second)
	target := config.TargetConfig{
		ID:       "agy-h",
		Provider: config.ProviderAgy,
		Env:      config.EnvSudo,
		User:     "h",
		Binary:   "/home/h/.local/bin/agy",
	}

	res, err := p.Warmup(context.Background(), target, "Claude and GPT models", config.DefaultPrompt)
	if err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if !res.Success || res.Model != "claude-sonnet-5-5-low" {
		t.Fatalf("unexpected warmup result: %+v", res)
	}
	if !strings.Contains(res.Output, "Hello!") {
		t.Fatalf("unexpected output: %q", res.Output)
	}

	last := mr.calls[len(mr.calls)-1]
	if last.name != "sudo" {
		t.Fatalf("expected sudo wrapper, got %q", last.name)
	}
	joined := strings.Join(last.args, " ")
	for _, want := range []string{
		"-n -u h --",
		"sh -c",
		"mktemp -d",
		`cd "$d"`,
		"-p",
		"--output-format text",
		"--print-timeout 45s",
		"--mode plan",
		"--disable-slash-commands",
		"--sandbox",
		"--model claude-sonnet-5-5-low",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in args %q", want, joined)
		}
	}
}

func TestAgyWarmupLocalUsesEmptyTempDir(t *testing.T) {
	var seenDir string
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			return []byte("Hello!"), nil, nil
		},
	}
	p := NewAgyProvider(mr, 45*time.Second)
	target := config.TargetConfig{
		ID:       "agy-local",
		Provider: config.ProviderAgy,
		Env:      config.EnvLocal,
		Binary:   "agy",
		Model:    "gemini-4-neon-low",
	}

	res, err := p.Warmup(context.Background(), target, "", config.DefaultPrompt)
	if err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got %+v", res)
	}
	if len(mr.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(mr.calls))
	}
	last := mr.calls[0]
	seenDir = last.dir
	if seenDir == "" {
		t.Fatal("expected non-empty temp Dir for local warmup")
	}
	tempRoot := filepath.Clean(os.TempDir())
	if !strings.HasPrefix(filepath.Clean(seenDir), tempRoot) {
		t.Fatalf("warmup Dir %q is not under os.TempDir() %q", seenDir, tempRoot)
	}
	if _, err := os.Stat(seenDir); !os.IsNotExist(err) {
		t.Fatalf("expected warmup temp Dir %q to be cleaned up, stat err=%v", seenDir, err)
	}

	joined := strings.Join(last.args, " ")
	for _, want := range []string{"-p", "--output-format text", "--mode plan", "--disable-slash-commands", "--sandbox", "--model gemini-4-neon-low"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in args %q", want, joined)
		}
	}
}

func TestAgyWarmupFallbackOnUnknownFlag(t *testing.T) {
	attempts := 0
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			attempts++
			if attempts == 1 {
				return nil, []byte("flag provided but not defined: -disable-slash-commands"), errors.New("exit status 2")
			}
			return []byte("Hello!"), nil, nil
		},
	}
	p := NewAgyProvider(mr, 45*time.Second)
	res, err := p.Warmup(context.Background(), config.TargetConfig{
		ID:       "agy-old",
		Provider: config.ProviderAgy,
		Env:      config.EnvLocal,
		Binary:   "agy",
		Model:    "gemini-4-neon-low",
	}, "", config.DefaultPrompt)
	if err != nil {
		t.Fatalf("expected fallback success, got %v", err)
	}
	if !res.Success || attempts != 2 || len(mr.calls) != 2 {
		t.Fatalf("expected 2 attempts and success, got attempts=%d res=%+v", attempts, res)
	}
	fallbackJoined := strings.Join(mr.calls[1].args, " ")
	for _, want := range []string{"--mode plan", "-p", "--output-format text", "--print-timeout 45s", "--model gemini-4-neon-low"} {
		if !strings.Contains(fallbackJoined, want) {
			t.Errorf("expected %q in fallback args %q", want, fallbackJoined)
		}
	}
	for _, unwanted := range []string{"--disable-slash-commands", "--sandbox"} {
		if strings.Contains(fallbackJoined, unwanted) {
			t.Errorf("did not expect %q in fallback args %q", unwanted, fallbackJoined)
		}
	}
}

func TestAgyWarmupNoFallbackOnRegularError(t *testing.T) {
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			return nil, []byte("network timeout"), errors.New("exit status 1")
		},
	}
	p := NewAgyProvider(mr, 45*time.Second)
	_, err := p.Warmup(context.Background(), config.TargetConfig{
		ID:       "agy-err",
		Provider: config.ProviderAgy,
		Env:      config.EnvLocal,
		Binary:   "agy",
	}, "", config.DefaultPrompt)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if len(mr.calls) != 1 {
		t.Fatalf("expected no retry on non-flag error, got %d calls", len(mr.calls))
	}
}
