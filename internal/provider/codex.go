package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
)

// DefaultCodexUsageURL is the ChatGPT backend endpoint for Codex quota usage.
const DefaultCodexUsageURL = "https://chatgpt.com/backend-api/wham/usage"

// codexDisabledFeatures lists verified built-in Codex features disabled during warmup.
var codexDisabledFeatures = []string{
	"shell_tool",
	"apps",
	"plugins",
	"hooks",
	"multi_agent",
}

// CodexProvider checks OpenAI Codex quota via wham/usage (with session JSONL fallback)
// and triggers minimal hardened warmups via `codex exec` in an empty temp dir.
type CodexProvider struct {
	Runner        CmdRunner
	HTTPClient    *http.Client
	UsageURL      string
	WarmupTimeout time.Duration
	Now           func() time.Time
}

// NewCodexProvider constructs a CodexProvider with sensible defaults.
func NewCodexProvider(runner CmdRunner, warmupTimeout time.Duration) *CodexProvider {
	if runner == nil {
		runner = OSRunner{}
	}
	if warmupTimeout <= 0 {
		warmupTimeout = 45 * time.Second
	}
	return &CodexProvider{
		Runner:        runner,
		HTTPClient:    &http.Client{Timeout: 15 * time.Second},
		UsageURL:      DefaultCodexUsageURL,
		WarmupTimeout: warmupTimeout,
		Now:           func() time.Time { return time.Now().UTC() },
	}
}

// Type returns "codex".
func (p *CodexProvider) Type() string {
	return config.ProviderCodex
}

type codexAuth struct {
	accessToken string
	accountID   string
}

type codexWindow struct {
	UsedPercent float64 `json:"used_percent"`
	ResetAt     int64   `json:"reset_at"`
	ResetsAt    int64   `json:"resets_at"`
}

type codexUsagePayload struct {
	RateLimit *struct {
		PrimaryWindow   *codexWindow `json:"primary_window"`
		SecondaryWindow *codexWindow `json:"secondary_window"`
	} `json:"rate_limit"`
	PrimaryWindow   *codexWindow `json:"primary_window"`
	SecondaryWindow *codexWindow `json:"secondary_window"`
}

// CheckQuota reads Codex auth.json (never logging tokens), queries wham/usage,
// and falls back to the latest ~/.codex/sessions/**/*.jsonl on API errors.
func (p *CodexProvider) CheckQuota(ctx context.Context, target config.TargetConfig) (QuotaStatus, error) {
	now := p.nowUTC()
	auth, ok := p.readAuth(ctx, target)
	if !ok || auth.accessToken == "" {
		return QuotaStatus{
			TargetID:      target.ID,
			Provider:      config.ProviderCodex,
			Authenticated: false,
			Source:        "auth_json",
			Error:         "not authenticated",
			CheckedAt:     now,
		}, nil
	}

	status, apiErr := p.fetchUsageAPI(ctx, target, auth, now)
	if apiErr == nil {
		return status, nil
	}

	// API unavailable: try latest local session JSONL fallback.
	if fbStatus, ok := p.readSessionFallback(target, now); ok {
		return fbStatus, nil
	}

	safeErr := redactSecret(apiErr.Error(), auth.accessToken)
	return QuotaStatus{
		TargetID:  target.ID,
		Provider:  config.ProviderCodex,
		CheckedAt: now,
		Error:     safeErr,
	}, fmt.Errorf("codex usage failed for %s: %s", target.ID, safeErr)
}

// Warmup runs a minimal hardened `codex exec` invocation inside an empty temp dir.
func (p *CodexProvider) Warmup(ctx context.Context, target config.TargetConfig, group string, prompt string) (WarmupResult, error) {
	start := time.Now()
	binary := target.Binary
	if binary == "" {
		binary = "codex"
	}

	localDir, cleanup, err := createLocalWarmupDir(target)
	if err != nil {
		return WarmupResult{
			TargetID: target.ID,
			Provider: config.ProviderCodex,
			Group:    group,
			Duration: time.Since(start),
			Error:    err.Error(),
		}, fmt.Errorf("codex warmup failed for %s: %w", target.ID, err)
	}
	defer cleanup()

	codexCD := codexWorkingDir(target, localDir)
	cliArgs := []string{
		"exec",
		"-s", "read-only",
		"--ephemeral",
		"--skip-git-repo-check",
		"--ignore-user-config",
		"--ignore-rules",
		"--no-subagents",
	}
	for _, feat := range codexDisabledFeatures {
		cliArgs = append(cliArgs, "--disable", feat)
	}
	if codexCD != "" {
		cliArgs = append(cliArgs, "-C", codexCD)
	}
	cliArgs = append(cliArgs, prompt)

	spec, err := BuildWarmupCommand(target, binary, cliArgs, localDir)
	if err != nil {
		return WarmupResult{
			TargetID: target.ID,
			Provider: config.ProviderCodex,
			Group:    group,
			Duration: time.Since(start),
			Error:    err.Error(),
		}, fmt.Errorf("codex warmup failed for %s: %w", target.ID, err)
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if p.WarmupTimeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, p.WarmupTimeout)
		defer cancel()
	}

	stdout, stderr, err := runSpec(runCtx, p.Runner, spec)
	if err != nil && isUnknownFlagError(string(stdout)+"\n"+string(stderr)) {
		baselineArgs := []string{
			"exec",
			"-s", "read-only",
			"--ephemeral",
			"--skip-git-repo-check",
		}
		if codexCD != "" {
			baselineArgs = append(baselineArgs, "-C", codexCD)
		}
		baselineArgs = append(baselineArgs, prompt)
		if baselineSpec, buildErr := BuildWarmupCommand(target, binary, baselineArgs, localDir); buildErr == nil {
			stdout, stderr, err = runSpec(runCtx, p.Runner, baselineSpec)
		}
	}
	duration := time.Since(start)
	res := WarmupResult{
		TargetID: target.ID,
		Provider: config.ProviderCodex,
		Group:    group,
		Duration: duration,
		Output:   TruncateOutput(strings.TrimSpace(string(stdout)), 200),
	}
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail == "" {
			detail = err.Error()
		}
		res.Error = TruncateOutput(detail, 240)
		return res, fmt.Errorf("codex warmup failed for %s: %s", target.ID, res.Error)
	}
	res.Success = true
	return res, nil
}

func codexWorkingDir(target config.TargetConfig, localDir string) string {
	switch target.Env {
	case config.EnvSudo, config.EnvWSL:
		return "."
	case config.EnvWindows:
		if runtime.GOOS != "windows" {
			return toWindowsPath(localDir)
		}
		return localDir
	default:
		return localDir
	}
}

func (p *CodexProvider) resolveHome(target config.TargetConfig) string {
	if strings.TrimSpace(target.Home) != "" {
		return target.Home
	}
	if target.Env == config.EnvSudo && target.User != "" {
		return filepath.Join("/home", target.User)
	}
	if target.Env == config.EnvWSL && target.User != "" {
		return "/home/" + target.User
	}
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}

func (p *CodexProvider) readAuth(ctx context.Context, target config.TargetConfig) (codexAuth, bool) {
	home := p.resolveHome(target)
	if home == "" {
		return codexAuth{}, false
	}
	authPath := filepath.Join(home, ".codex", "auth.json")

	var raw []byte
	var err error
	if target.Env == config.EnvSudo || target.Env == config.EnvWSL {
		name, args, env := BuildCommand(target, "cat", []string{authPath})
		raw, _, err = p.Runner.Run(ctx, name, args, env)
	} else {
		raw, err = os.ReadFile(authPath)
	}
	if err != nil {
		return codexAuth{}, false
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		AccountID   string `json:"account_id"`
		Tokens      *struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return codexAuth{}, false
	}
	auth := codexAuth{
		accessToken: strings.TrimSpace(parsed.AccessToken),
		accountID:   strings.TrimSpace(parsed.AccountID),
	}
	if parsed.Tokens != nil {
		if auth.accessToken == "" {
			auth.accessToken = strings.TrimSpace(parsed.Tokens.AccessToken)
		}
		if auth.accountID == "" {
			auth.accountID = strings.TrimSpace(parsed.Tokens.AccountID)
		}
	}
	return auth, auth.accessToken != ""
}

func (p *CodexProvider) fetchUsageAPI(ctx context.Context, target config.TargetConfig, auth codexAuth, now time.Time) (QuotaStatus, error) {
	url := p.UsageURL
	if url == "" {
		url = DefaultCodexUsageURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return QuotaStatus{}, errors.New("build usage request failed")
	}
	req.Header.Set("Authorization", "Bearer "+auth.accessToken)
	if auth.accountID != "" {
		req.Header.Set("ChatGPT-Account-Id", auth.accountID)
	}
	req.Header.Set("Accept", "application/json")

	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return QuotaStatus{}, fmt.Errorf("usage request error: %s", redactSecret(err.Error(), auth.accessToken))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return QuotaStatus{
			TargetID:      target.ID,
			Provider:      config.ProviderCodex,
			Authenticated: false,
			Source:        "wham_usage",
			Error:         "not authenticated",
			CheckedAt:     now,
		}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QuotaStatus{}, fmt.Errorf("usage API returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return QuotaStatus{}, errors.New("read usage response failed")
	}

	group, err := parseCodexUsageJSON(body)
	if err != nil {
		return QuotaStatus{}, err
	}

	return QuotaStatus{
		TargetID:      target.ID,
		Provider:      config.ProviderCodex,
		Authenticated: true,
		Groups:        []GroupStatus{group},
		NeedsWarmup:   group.NeedsWarmup,
		Source:        "wham_usage",
		CheckedAt:     now,
	}, nil
}

func parseCodexUsageJSON(body []byte) (GroupStatus, error) {
	var payload codexUsagePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return GroupStatus{}, errors.New("invalid usage API JSON")
	}
	primary := payload.PrimaryWindow
	secondary := payload.SecondaryWindow
	if payload.RateLimit != nil {
		if payload.RateLimit.PrimaryWindow != nil {
			primary = payload.RateLimit.PrimaryWindow
		}
		if payload.RateLimit.SecondaryWindow != nil {
			secondary = payload.RateLimit.SecondaryWindow
		}
	}
	return buildCodexGroupStatus(primary, secondary)
}

func buildCodexGroupStatus(primary, secondary *codexWindow) (GroupStatus, error) {
	var chosen *codexWindow
	windowName := "weekly"
	if secondary != nil {
		chosen = secondary
	} else if primary != nil {
		chosen = primary
		windowName = "primary"
	}
	if chosen == nil {
		return GroupStatus{}, errors.New("usage payload missing primary/secondary window")
	}

	used := chosen.UsedPercent
	if math.IsNaN(used) {
		return GroupStatus{}, errors.New("usage payload has NaN used_percent")
	}
	remaining := 100 - used
	if remaining < 0 {
		remaining = 0
	}
	if remaining > 100 {
		remaining = 100
	}

	var resetPtr *time.Time
	resetUnix := chosen.ResetAt
	if resetUnix <= 0 {
		resetUnix = chosen.ResetsAt
	}
	if resetUnix > 0 {
		t := time.Unix(resetUnix, 0).UTC()
		resetPtr = &t
	}

	return GroupStatus{
		Name:         "codex",
		Window:       windowName,
		RemainingPct: remaining,
		ResetTime:    resetPtr,
		NeedsWarmup:  used == 0,
	}, nil
}

func (p *CodexProvider) readSessionFallback(target config.TargetConfig, now time.Time) (QuotaStatus, bool) {
	if target.Env == config.EnvSudo || target.Env == config.EnvWSL {
		return QuotaStatus{}, false
	}
	home := p.resolveHome(target)
	if home == "" {
		return QuotaStatus{}, false
	}
	sessionsRoot := filepath.Join(home, ".codex", "sessions")
	type fileWithTime struct {
		path string
		mod  time.Time
	}
	var files []fileWithTime
	err := filepath.WalkDir(sessionsRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil //nolint:nilerr // best-effort fallback ignores unreadable session files
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		if info, statErr := d.Info(); statErr == nil {
			files = append(files, fileWithTime{path: path, mod: info.ModTime()})
		}
		return nil
	})
	if err != nil || len(files) == 0 {
		return QuotaStatus{}, false
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].mod.After(files[j].mod)
	})

	// Inspect up to the 5 most recent session files.
	limit := min(5, len(files))
	for _, f := range files[:limit] {
		if group, ok := parseSessionFileRateLimits(f.path); ok {
			return QuotaStatus{
				TargetID:      target.ID,
				Provider:      config.ProviderCodex,
				Authenticated: true,
				Groups:        []GroupStatus{group},
				NeedsWarmup:   group.NeedsWarmup,
				Source:        "session_fallback",
				CheckedAt:     now,
			}, true
		}
	}
	return QuotaStatus{}, false
}

func parseSessionFileRateLimits(path string) (GroupStatus, bool) {
	f, err := os.Open(path)
	if err != nil {
		return GroupStatus{}, false
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var lastGroup GroupStatus
	found := false
	for scanner.Scan() {
		line := scanner.Bytes()
		if !strings.Contains(string(line), "rate_limits") {
			continue
		}
		var evt struct {
			RateLimits *struct {
				Primary   *codexWindow `json:"primary"`
				Secondary *codexWindow `json:"secondary"`
			} `json:"rate_limits"`
			Payload *struct {
				RateLimits *struct {
					Primary   *codexWindow `json:"primary"`
					Secondary *codexWindow `json:"secondary"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(line, &evt); err != nil {
			continue
		}
		rl := evt.RateLimits
		if rl == nil && evt.Payload != nil {
			rl = evt.Payload.RateLimits
		}
		if rl == nil {
			continue
		}
		if gs, err := buildCodexGroupStatus(rl.Primary, rl.Secondary); err == nil {
			lastGroup = gs
			found = true
		}
	}
	return lastGroup, found
}

func redactSecret(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[REDACTED]")
}

func (p *CodexProvider) nowUTC() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}
