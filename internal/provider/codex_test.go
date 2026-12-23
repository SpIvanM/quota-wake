package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
)

func TestCodexCheckQuotaAPI(t *testing.T) {
	const secretToken = "super-secret-oauth-token-12345"

	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	authJSON := `{"tokens":{"access_token":"` + secretToken + `","account_id":"acct-42"}}`
	if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(authJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotAuth, gotAcct string
	var body string
	var statusCode int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAcct = r.Header.Get("ChatGPT-Account-Id")
		w.WriteHeader(statusCode)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	target := config.TargetConfig{
		ID:       "codex-local",
		Provider: config.ProviderCodex,
		Env:      config.EnvLocal,
		Binary:   "codex",
		Home:     home,
	}

	tests := []struct {
		name       string
		statusCode int
		body       string
		wantAuth   bool
		wantWarmup bool
		wantPct    float64
		wantWindow string
	}{
		{
			name:       "secondary weekly 0 percent used triggers warmup",
			statusCode: http.StatusOK,
			body:       `{"rate_limit":{"primary_window":{"used_percent":25},"secondary_window":{"used_percent":0,"reset_at":1798000000}}}`,
			wantAuth:   true,
			wantWarmup: true,
			wantPct:    100,
			wantWindow: "weekly",
		},
		{
			name:       "secondary weekly 1 percent used skips warmup",
			statusCode: http.StatusOK,
			body:       `{"rate_limit":{"primary_window":{"used_percent":0},"secondary_window":{"used_percent":1}}}`,
			wantAuth:   true,
			wantWarmup: false,
			wantPct:    99,
			wantWindow: "weekly",
		},
		{
			name:       "fallback to primary when secondary is nil",
			statusCode: http.StatusOK,
			body:       `{"rate_limit":{"primary_window":{"used_percent":0},"secondary_window":null}}`,
			wantAuth:   true,
			wantWarmup: true,
			wantPct:    100,
			wantWindow: "primary",
		},
		{
			name:       "401 yields unauthenticated without leaking token",
			statusCode: http.StatusUnauthorized,
			body:       `{"error":"unauthorized"}`,
			wantAuth:   false,
			wantWarmup: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			statusCode = tc.statusCode
			body = tc.body

			p := NewCodexProvider(&mockRunner{
				handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
					return nil, nil, nil
				},
			}, 45*time.Second)
			p.UsageURL = srv.URL

			st, err := p.CheckQuota(context.Background(), target)
			if err != nil {
				if strings.Contains(err.Error(), secretToken) {
					t.Fatal("secret token leaked in error!")
				}
				t.Fatalf("CheckQuota: %v", err)
			}
			if gotAuth != "Bearer "+secretToken || gotAcct != "acct-42" {
				t.Fatalf("unexpected headers auth=%q acct=%q", gotAuth, gotAcct)
			}
			if st.Authenticated != tc.wantAuth || st.NeedsWarmup != tc.wantWarmup {
				t.Fatalf("got auth=%v warmup=%v, want auth=%v warmup=%v", st.Authenticated, st.NeedsWarmup, tc.wantAuth, tc.wantWarmup)
			}
			if strings.Contains(st.Error, secretToken) || strings.Contains(st.Source, secretToken) {
				t.Fatal("secret token leaked in status!")
			}
			if tc.wantAuth {
				if len(st.Groups) != 1 || st.Groups[0].RemainingPct != tc.wantPct || st.Groups[0].Window != tc.wantWindow {
					t.Fatalf("unexpected groups: %+v", st.Groups)
				}
			}
		})
	}
}

func TestCodexUnauthenticatedWhenNoAuthFile(t *testing.T) {
	home := t.TempDir()
	p := NewCodexProvider(nil, 45*time.Second)
	st, err := p.CheckQuota(context.Background(), config.TargetConfig{
		ID:       "codex-missing",
		Provider: config.ProviderCodex,
		Env:      config.EnvLocal,
		Binary:   "codex",
		Home:     home,
	})
	if err != nil {
		t.Fatalf("expected clean unauth status, got err: %v", err)
	}
	if st.Authenticated || st.NeedsWarmup {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestCodexSessionJSONLFallback(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	sessDir := filepath.Join(codexDir, "sessions", "2026", "12", "22")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(`{"tokens":{"access_token":"tok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":10},"secondary":{"used_percent":0,"resets_at":1798000000}}}}` + "\n"
	if err := os.WriteFile(filepath.Join(sessDir, "rollout-1.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	p := NewCodexProvider(nil, 45*time.Second)
	p.UsageURL = srv.URL

	st, err := p.CheckQuota(context.Background(), config.TargetConfig{
		ID:       "codex-fallback",
		Provider: config.ProviderCodex,
		Env:      config.EnvLocal,
		Binary:   "codex",
		Home:     home,
	})
	if err != nil {
		t.Fatalf("CheckQuota fallback: %v", err)
	}
	if !st.Authenticated || !st.NeedsWarmup || st.Source != "session_fallback" {
		t.Fatalf("unexpected fallback status: %+v", st)
	}
}

func TestCodexWarmupCommand(t *testing.T) {
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			return []byte("Hello!"), nil, nil
		},
	}
	p := NewCodexProvider(mr, 45*time.Second)
	res, err := p.Warmup(context.Background(), config.TargetConfig{
		ID:       "codex-local",
		Provider: config.ProviderCodex,
		Env:      config.EnvLocal,
		Binary:   "codex",
	}, "weekly", config.DefaultPrompt)
	if err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if !res.Success || !strings.Contains(res.Output, "Hello!") {
		t.Fatalf("unexpected warmup result: %+v", res)
	}
	if len(mr.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(mr.calls))
	}
	call := mr.calls[0]
	if call.dir == "" {
		t.Fatal("expected non-empty temp Dir for local codex warmup")
	}
	tempRoot := filepath.Clean(os.TempDir())
	if !strings.HasPrefix(filepath.Clean(call.dir), tempRoot) {
		t.Fatalf("warmup Dir %q is not under os.TempDir() %q", call.dir, tempRoot)
	}
	if _, err := os.Stat(call.dir); !os.IsNotExist(err) {
		t.Fatalf("expected warmup temp Dir %q to be cleaned up, stat err=%v", call.dir, err)
	}

	wantArgs := []string{
		"exec",
		"-s", "read-only",
		"--ephemeral",
		"--skip-git-repo-check",
		"--ignore-user-config",
		"--ignore-rules",
		"--no-subagents",
		"--disable", "shell_tool",
		"--disable", "apps",
		"--disable", "plugins",
		"--disable", "hooks",
		"--disable", "multi_agent",
		"-C", call.dir,
		config.DefaultPrompt,
	}
	if strings.Join(call.args, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("got args %v, want %v", call.args, wantArgs)
	}
}

func TestCodexWarmupSudoUsesTempDirWrapper(t *testing.T) {
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			return []byte("Hello!"), nil, nil
		},
	}
	p := NewCodexProvider(mr, 45*time.Second)
	res, err := p.Warmup(context.Background(), config.TargetConfig{
		ID:       "codex-h",
		Provider: config.ProviderCodex,
		Env:      config.EnvSudo,
		User:     "h",
		Binary:   "codex",
	}, "weekly", config.DefaultPrompt)
	if err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got %+v", res)
	}
	call := mr.calls[0]
	if call.name != "sudo" {
		t.Fatalf("expected sudo, got %q", call.name)
	}
	joined := strings.Join(call.args, " ")
	for _, want := range []string{
		"sh -c",
		"mktemp -d",
		`cd "$d"`,
		"exec -s read-only --ephemeral --skip-git-repo-check --ignore-user-config --ignore-rules --no-subagents",
		"--disable shell_tool",
		"--disable apps",
		"--disable plugins",
		"--disable hooks",
		"--disable multi_agent",
		"-C .",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in args %q", want, joined)
		}
	}
}

func TestCodexWarmupWindowsExeAndPathWithSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("WSL->Windows interop path translation test")
	}

	spaceTempBase := filepath.Join(t.TempDir(), "Alice Smith", "AppData", "Local", "Temp")
	if err := os.MkdirAll(spaceTempBase, 0o700); err != nil {
		t.Fatal(err)
	}
	prev := windowsTempBaseFunc
	windowsTempBaseFunc = func(_ string) string { return spaceTempBase }
	t.Cleanup(func() { windowsTempBaseFunc = prev })

	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			return []byte("Hello!"), nil, nil
		},
	}
	p := NewCodexProvider(mr, 45*time.Second)
	bin := "/mnt/c/Users/Alice Smith/AppData/Local/Programs/codex.exe"
	res, err := p.Warmup(context.Background(), config.TargetConfig{
		ID:       "codex-win",
		Provider: config.ProviderCodex,
		Env:      config.EnvWindows,
		Binary:   bin,
	}, "weekly", config.DefaultPrompt)
	if err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got %+v", res)
	}
	call := mr.calls[0]
	if call.name != bin {
		t.Fatalf("expected direct .exe call %q, got %q", bin, call.name)
	}
	if !strings.HasPrefix(call.dir, spaceTempBase) {
		t.Fatalf("expected Dir under %q, got %q", spaceTempBase, call.dir)
	}
	if _, err := os.Stat(call.dir); !os.IsNotExist(err) {
		t.Fatalf("expected warmup temp Dir %q to be cleaned up, stat err=%v", call.dir, err)
	}
	joined := strings.Join(call.args, " ")
	if strings.Contains(joined, "%TEMP%") || strings.Contains(joined, "cd /d") || strings.Contains(joined, "&&") {
		t.Fatalf("unexpected shell chaining in args: %q", joined)
	}

	// Verify WSL->Windows translation preserves spaces verbatim for -C.
	wslSpacePath := "/mnt/c/Users/Alice Smith/AppData/Local/Temp/quota-wake-warmup-999"
	gotCD := codexWorkingDir(config.TargetConfig{Env: config.EnvWindows}, wslSpacePath)
	wantCD := `C:\Users\Alice Smith\AppData\Local\Temp\quota-wake-warmup-999`
	if gotCD != wantCD {
		t.Fatalf("codexWorkingDir = %q, want %q", gotCD, wantCD)
	}
}

func TestCodexWarmupFallbackOnUnexpectedArgument(t *testing.T) {
	attempts := 0
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			attempts++
			if attempts == 1 {
				return nil, []byte("error: unexpected argument '--ignore-user-config' found"), os.ErrInvalid
			}
			return []byte("Hello!"), nil, nil
		},
	}
	p := NewCodexProvider(mr, 45*time.Second)
	res, err := p.Warmup(context.Background(), config.TargetConfig{
		ID:       "codex-old",
		Provider: config.ProviderCodex,
		Env:      config.EnvLocal,
		Binary:   "codex",
	}, "weekly", config.DefaultPrompt)
	if err != nil {
		t.Fatalf("expected fallback success, got %v", err)
	}
	if !res.Success || attempts != 2 || len(mr.calls) != 2 {
		t.Fatalf("expected 2 attempts and success, got attempts=%d res=%+v", attempts, res)
	}
	wantFallback := []string{
		"exec",
		"-s", "read-only",
		"--ephemeral",
		"--skip-git-repo-check",
		"-C", mr.calls[1].dir,
		config.DefaultPrompt,
	}
	if strings.Join(mr.calls[1].args, "|") != strings.Join(wantFallback, "|") {
		t.Fatalf("fallback args = %v, want %v", mr.calls[1].args, wantFallback)
	}
}

func TestCodexWarmupCmdRejectsMetacharactersWithoutExec(t *testing.T) {
	mr := &mockRunner{
		handler: func(_ string, _ []string, _ []string) ([]byte, []byte, error) {
			return []byte("should not run"), nil, nil
		},
	}
	p := NewCodexProvider(mr, 45*time.Second)
	_, err := p.Warmup(context.Background(), config.TargetConfig{
		ID:       "codex-cmd",
		Provider: config.ProviderCodex,
		Env:      config.EnvWindows,
		Binary:   "/mnt/c/tools/codex.cmd",
	}, "weekly", "hello & whoami")
	if err == nil {
		t.Fatal("expected error rejecting cmd metacharacter, got nil")
	}
	if len(mr.calls) != 0 {
		t.Fatalf("expected 0 runner calls on rejected metacharacter, got %d", len(mr.calls))
	}
}
