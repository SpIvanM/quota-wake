package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
)

const agyFamilyListMarker = "models within this group:"

// AgyProvider checks Antigravity CLI quotas via `agy usage --json` and triggers minimal warmups.
type AgyProvider struct {
	Runner        CmdRunner
	WarmupTimeout time.Duration
	Now           func() time.Time
}

// NewAgyProvider constructs an AgyProvider with default OS runner if runner is nil.
func NewAgyProvider(runner CmdRunner, warmupTimeout time.Duration) *AgyProvider {
	if runner == nil {
		runner = OSRunner{}
	}
	if warmupTimeout <= 0 {
		warmupTimeout = 45 * time.Second
	}
	return &AgyProvider{
		Runner:        runner,
		WarmupTimeout: warmupTimeout,
		Now:           func() time.Time { return time.Now().UTC() },
	}
}

// Type returns "agy".
func (p *AgyProvider) Type() string {
	return config.ProviderAgy
}

type rawAgyBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window"`
	RemainingFraction float64 `json:"remaining_fraction"`
	Disabled          bool    `json:"disabled"`
	ResetTime         string  `json:"reset_time"`
}

type rawAgyGroup struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Buckets     []rawAgyBucket `json:"buckets"`
}

type rawAgyData struct {
	Groups *[]rawAgyGroup `json:"groups"`
}

type rawAgyCommand struct {
	Data *rawAgyData `json:"data"`
}

type rawAgyEnvelope struct {
	Status  string         `json:"status"`
	Command *rawAgyCommand `json:"command"`
	Data    *rawAgyData    `json:"data"`
	Groups  *[]rawAgyGroup `json:"groups"`
}

type agyModelInfo struct {
	Slug        string `json:"slug"`
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Name        string `json:"name"`
}

// CheckQuota executes `<binary> usage --json` and evaluates the strict 100% rule per group.
func (p *AgyProvider) CheckQuota(ctx context.Context, target config.TargetConfig) (QuotaStatus, error) {
	now := p.nowUTC()
	name, args, env := BuildCommand(target, target.Binary, []string{"usage", "--json"})
	stdout, stderr, err := p.Runner.Run(ctx, name, args, env)
	if err != nil {
		combined := strings.ToLower(string(stdout) + "\n" + string(stderr))
		if looksUnauthenticated(combined) {
			return QuotaStatus{
				TargetID:      target.ID,
				Provider:      config.ProviderAgy,
				Authenticated: false,
				Source:        "cli",
				Error:         "not authenticated",
				CheckedAt:     now,
			}, nil
		}
		detail := strings.TrimSpace(string(stderr))
		if detail == "" {
			detail = err.Error()
		}
		return QuotaStatus{
			TargetID:  target.ID,
			Provider:  config.ProviderAgy,
			CheckedAt: now,
			Error:     TruncateOutput(detail, 240),
		}, fmt.Errorf("agy usage failed for %s: %s", target.ID, TruncateOutput(detail, 240))
	}

	if looksUnauthenticated(strings.ToLower(string(stdout))) && !bytes.Contains(stdout, []byte("groups")) {
		return QuotaStatus{
			TargetID:      target.ID,
			Provider:      config.ProviderAgy,
			Authenticated: false,
			Source:        "cli",
			Error:         "not authenticated",
			CheckedAt:     now,
		}, nil
	}

	groups, err := ParseAgyUsageJSON(stdout)
	if err != nil {
		return QuotaStatus{
			TargetID:  target.ID,
			Provider:  config.ProviderAgy,
			CheckedAt: now,
			Error:     err.Error(),
		}, fmt.Errorf("agy parse usage for %s: %w", target.ID, err)
	}

	needsWarmup := false
	for _, g := range groups {
		if g.NeedsWarmup {
			needsWarmup = true
			break
		}
	}

	return QuotaStatus{
		TargetID:      target.ID,
		Provider:      config.ProviderAgy,
		Authenticated: true,
		Groups:        groups,
		NeedsWarmup:   needsWarmup,
		Source:        "cli",
		CheckedAt:     now,
	}, nil
}

// Warmup runs a minimal single-turn hardened `agy -p <prompt>` invocation inside an empty temp dir.
func (p *AgyProvider) Warmup(ctx context.Context, target config.TargetConfig, group string, prompt string) (WarmupResult, error) {
	start := time.Now()
	model := strings.TrimSpace(target.Model)
	if model == "" && group != "" {
		model = p.selectModelForGroup(ctx, target, group)
	}

	timeout := p.WarmupTimeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	cliArgs := []string{
		"-p", prompt,
		"--output-format", "text",
		"--print-timeout", timeout.String(),
		"--mode", "plan",
		"--disable-slash-commands",
		"--sandbox",
	}
	if model != "" {
		cliArgs = append(cliArgs, "--model", model)
	}

	localDir, cleanup, err := createLocalWarmupDir(target)
	if err != nil {
		return WarmupResult{
			TargetID: target.ID,
			Provider: config.ProviderAgy,
			Group:    group,
			Model:    model,
			Duration: time.Since(start),
			Error:    err.Error(),
		}, fmt.Errorf("agy warmup failed for %s: %w", target.ID, err)
	}
	defer cleanup()

	spec, err := BuildWarmupCommand(target, target.Binary, cliArgs, localDir)
	if err != nil {
		return WarmupResult{
			TargetID: target.ID,
			Provider: config.ProviderAgy,
			Group:    group,
			Model:    model,
			Duration: time.Since(start),
			Error:    err.Error(),
		}, fmt.Errorf("agy warmup failed for %s: %w", target.ID, err)
	}

	stdout, stderr, err := runSpec(ctx, p.Runner, spec)
	if err != nil && isUnknownFlagError(string(stdout)+"\n"+string(stderr)) {
		baselineArgs := []string{
			"--mode", "plan",
			"-p", prompt,
			"--output-format", "text",
			"--print-timeout", timeout.String(),
		}
		if model != "" {
			baselineArgs = append(baselineArgs, "--model", model)
		}
		if baselineSpec, buildErr := BuildWarmupCommand(target, target.Binary, baselineArgs, localDir); buildErr == nil {
			stdout, stderr, err = runSpec(ctx, p.Runner, baselineSpec)
		}
	}
	duration := time.Since(start)
	res := WarmupResult{
		TargetID: target.ID,
		Provider: config.ProviderAgy,
		Group:    group,
		Model:    model,
		Duration: duration,
		Output:   TruncateOutput(strings.TrimSpace(string(stdout)), 200),
	}
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail == "" {
			detail = err.Error()
		}
		res.Error = TruncateOutput(detail, 240)
		return res, fmt.Errorf("agy warmup failed for %s: %s", target.ID, res.Error)
	}
	res.Success = true
	return res, nil
}

// ParseAgyUsageJSON decodes `agy usage --json` output into normalized GroupStatus entries.
func ParseAgyUsageJSON(raw []byte) ([]GroupStatus, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty usage JSON payload")
	}

	var env rawAgyEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("invalid usage JSON: %w", err)
	}
	if strings.EqualFold(strings.TrimSpace(env.Status), "ERROR") {
		return nil, errors.New("usage payload reported status ERROR")
	}

	groupsPtr := resolveAgyGroups(env)
	if groupsPtr == nil {
		return nil, errors.New("usage JSON missing groups")
	}

	out := make([]GroupStatus, 0, len(*groupsPtr))
	for _, rg := range *groupsPtr {
		bucket, ok := selectTargetBucket(rg.Buckets)
		gs := GroupStatus{
			Name:     rg.Name,
			Families: extractFamilyNames(rg.Description),
		}
		if ok {
			gs.Window = bucket.Window
			gs.Disabled = bucket.Disabled
			gs.ResetTime = parseOptionalRFC3339(bucket.ResetTime)
			gs.RemainingPct = computeAgyPct(bucket.RemainingFraction, bucket.Disabled)
			gs.NeedsWarmup = !bucket.Disabled && !math.IsNaN(bucket.RemainingFraction) && bucket.RemainingFraction >= AgyFullQuotaThreshold
		}
		out = append(out, gs)
	}
	return out, nil
}

func resolveAgyGroups(env rawAgyEnvelope) *[]rawAgyGroup {
	if env.Command != nil && env.Command.Data != nil && env.Command.Data.Groups != nil {
		return env.Command.Data.Groups
	}
	if env.Data != nil && env.Data.Groups != nil {
		return env.Data.Groups
	}
	return env.Groups
}

// selectTargetBucket picks the weekly bucket if present; otherwise falls back to
// the first non-disabled bucket (or first bucket overall).
func selectTargetBucket(buckets []rawAgyBucket) (rawAgyBucket, bool) {
	if len(buckets) == 0 {
		return rawAgyBucket{}, false
	}
	for _, b := range buckets {
		if strings.EqualFold(strings.TrimSpace(b.Window), "weekly") ||
			strings.Contains(strings.ToLower(b.ID), "weekly") {
			return b, true
		}
	}
	for _, b := range buckets {
		if !b.Disabled {
			return b, true
		}
	}
	return buckets[0], true
}

func computeAgyPct(fraction float64, disabled bool) float64 {
	if disabled || math.IsNaN(fraction) {
		return 0
	}
	pct := fraction * 100
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func parseOptionalRFC3339(raw string) *time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return nil
	}
	utc := parsed.UTC()
	if utc.Unix() <= 0 {
		return nil
	}
	return &utc
}

func extractFamilyNames(description string) []string {
	idx := strings.Index(strings.ToLower(description), agyFamilyListMarker)
	if idx < 0 {
		return nil
	}
	after := description[idx+len(agyFamilyListMarker):]
	if line, _, ok := strings.Cut(after, "\n"); ok {
		after = line
	}
	after = strings.TrimSuffix(after, "\r")
	var families []string
	for _, part := range strings.Split(after, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			families = append(families, part)
		}
	}
	return families
}

func (p *AgyProvider) selectModelForGroup(ctx context.Context, target config.TargetConfig, groupName string) string {
	// Fetch families from usage JSON so model selection stays accurate even if Warmup is called standalone.
	var families []string
	uName, uArgs, uEnv := BuildCommand(target, target.Binary, []string{"usage", "--json"})
	if stdout, _, err := p.Runner.Run(ctx, uName, uArgs, uEnv); err == nil {
		if groups, err := ParseAgyUsageJSON(stdout); err == nil {
			for _, g := range groups {
				if strings.EqualFold(g.Name, groupName) {
					families = g.Families
					break
				}
			}
		}
	}

	mName, mArgs, mEnv := BuildCommand(target, target.Binary, []string{"models", "--json"})
	modelsStdout, _, err := p.Runner.Run(ctx, mName, mArgs, mEnv)
	if err != nil {
		// Fallback to plain `agy models` tab-separated output.
		mName, mArgs, mEnv = BuildCommand(target, target.Binary, []string{"models"})
		modelsStdout, _, err = p.Runner.Run(ctx, mName, mArgs, mEnv)
		if err != nil {
			return ""
		}
	}

	models := parseAgyModels(modelsStdout)
	return pickBestModel(models, groupName, families)
}

func parseAgyModels(raw []byte) []agyModelInfo {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}

	// Try JSON envelope/object/array first.
	var asSlice []agyModelInfo
	if err := json.Unmarshal(trimmed, &asSlice); err == nil && len(asSlice) > 0 {
		return normalizeModels(asSlice)
	}
	var asObj struct {
		Models  []agyModelInfo `json:"models"`
		Command struct {
			Data struct {
				Models []agyModelInfo `json:"models"`
			} `json:"data"`
		} `json:"command"`
		Data struct {
			Models []agyModelInfo `json:"models"`
		} `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &asObj); err == nil {
		switch {
		case len(asObj.Models) > 0:
			return normalizeModels(asObj.Models)
		case len(asObj.Command.Data.Models) > 0:
			return normalizeModels(asObj.Command.Data.Models)
		case len(asObj.Data.Models) > 0:
			return normalizeModels(asObj.Data.Models)
		}
	}

	// Fallback: tab-separated lines (`slug\tDisplay Name`).
	var models []agyModelInfo
	for _, line := range strings.Split(strings.ReplaceAll(string(trimmed), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "fetching available models") || strings.HasPrefix(lower, "error:") {
			continue
		}
		slug, display, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		slug = strings.TrimSpace(slug)
		if slug != "" {
			models = append(models, agyModelInfo{Slug: slug, DisplayName: strings.TrimSpace(display)})
		}
	}
	return models
}

func normalizeModels(in []agyModelInfo) []agyModelInfo {
	out := make([]agyModelInfo, 0, len(in))
	for _, m := range in {
		if m.Slug == "" {
			m.Slug = m.ID
		}
		if m.DisplayName == "" {
			m.DisplayName = m.Name
		}
		if strings.TrimSpace(m.Slug) != "" {
			out = append(out, m)
		}
	}
	return out
}

func pickBestModel(models []agyModelInfo, groupName string, families []string) string {
	if len(models) == 0 {
		return ""
	}
	// First match against explicit family names from group description.
	for _, fam := range families {
		famLower := strings.ToLower(strings.TrimSpace(fam))
		if famLower == "" {
			continue
		}
		for _, m := range models {
			if strings.Contains(strings.ToLower(m.DisplayName), famLower) ||
				strings.Contains(strings.ToLower(m.Slug), strings.ReplaceAll(famLower, " ", "-")) {
				return m.Slug
			}
		}
	}
	// Fallback: match significant group name keywords (e.g. gemini, claude, gpt).
	for _, token := range []string{"gemini", "claude", "gpt", "o3", "o4"} {
		if !strings.Contains(strings.ToLower(groupName), token) {
			continue
		}
		for _, m := range models {
			if strings.Contains(strings.ToLower(m.Slug), token) || strings.Contains(strings.ToLower(m.DisplayName), token) {
				return m.Slug
			}
		}
	}
	return ""
}

func looksUnauthenticated(lower string) bool {
	for _, marker := range []string{
		"not authenticated",
		"unauthenticated",
		"login required",
		"please sign in",
		"please authenticate",
		"no credentials",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (p *AgyProvider) nowUTC() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}
