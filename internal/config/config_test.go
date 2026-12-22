package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestDefaultConfigAndMarshal(t *testing.T) {
	targets := []TargetConfig{
		{
			ID:            "agy-local",
			Provider:      ProviderAgy,
			Env:           EnvLocal,
			Binary:        "/home/ivanm/.local/bin/agy",
			CheckInterval: "24h",
			Enabled:       true,
		},
		{
			ID:            "codex-local",
			Provider:      ProviderCodex,
			Env:           EnvLocal,
			Binary:        "codex",
			CheckInterval: "12h",
			Enabled:       true,
		},
	}

	cfg := DefaultConfig(targets)
	if cfg.Warmup.Prompt != DefaultPrompt {
		t.Fatalf("got prompt %q, want %q", cfg.Warmup.Prompt, DefaultPrompt)
	}
	if cfg.Version != CurrentVersion {
		t.Fatalf("got version %d, want %d", cfg.Version, CurrentVersion)
	}
	if cfg.AgentInstructions == "" {
		t.Fatal("expected non-empty AgentInstructions")
	}
	for _, needle := range []string{
		"check_interval",
		"schedule.daily_at",
		"enabled",
		"prompt",
		"auto_update",
		"quota-wake schedule sync",
		"quota-wake self-update",
		"quota-wake run --dry-run",
	} {
		if !strings.Contains(cfg.AgentInstructions, needle) {
			t.Errorf("AgentInstructions missing %q", needle)
		}
	}
	if !cfg.AutoUpdateEnabled() {
		t.Fatal("expected AutoUpdateEnabled() true by default")
	}
	if got := cfg.EffectiveAutoUpdateRepo(); got != DefaultAutoUpdateRepo {
		t.Fatalf("got auto_update.repo %q, want %q", got, DefaultAutoUpdateRepo)
	}
	if got := cfg.EffectiveAutoUpdateInterval(); got != 24*time.Hour {
		t.Fatalf("got auto_update.check_interval %v, want 24h", got)
	}

	if err := Validate(cfg); err != nil {
		t.Fatalf("Validate(DefaultConfig): %v", err)
	}

	data, err := MarshalWithComments(cfg)
	if err != nil {
		t.Fatalf("MarshalWithComments: %v", err)
	}
	text := string(data)
	if !strings.HasPrefix(text, "# quota-wake configuration") {
		t.Errorf("expected header comment, got prefix: %q", text[:min(40, len(text))])
	}
	if !strings.Contains(text, "quota-wake run --dry-run") {
		t.Error("marshaled YAML missing dry-run guidance")
	}

	var roundTrip Config
	if err := yaml.Unmarshal(data, &roundTrip); err != nil {
		t.Fatalf("round-trip unmarshal: %v", err)
	}
	if err := Validate(&roundTrip); err != nil {
		t.Fatalf("Validate(roundTrip): %v", err)
	}
	if len(roundTrip.Targets) != 2 || roundTrip.Warmup.Prompt != DefaultPrompt {
		t.Fatalf("round-trip mismatch: %+v", roundTrip)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "config.yaml")

	cfg := DefaultConfig([]TargetConfig{
		{
			ID:       "agy-h",
			Provider: ProviderAgy,
			Env:      EnvSudo,
			User:     "h",
			Binary:   "/home/h/.local/bin/agy",
			Enabled:  true,
		},
	})
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("expected restrictive perms, got %o", info.Mode().Perm())
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded.Targets) != 1 || loaded.Targets[0].ID != "agy-h" {
		t.Fatalf("unexpected loaded targets: %+v", loaded.Targets)
	}
	if loaded.EffectiveCheckInterval(loaded.Targets[0]) != 24*time.Hour {
		t.Fatalf("expected default 24h check interval, got %v", loaded.EffectiveCheckInterval(loaded.Targets[0]))
	}
	if loaded.EffectivePrompt(loaded.Targets[0]) != DefaultPrompt {
		t.Fatalf("unexpected effective prompt: %q", loaded.EffectivePrompt(loaded.Targets[0]))
	}
	if loaded.EffectiveTimeout() != 45*time.Second {
		t.Fatalf("unexpected effective timeout: %v", loaded.EffectiveTimeout())
	}
}

func TestValidateRejectsInvalidConfigs(t *testing.T) {
	validBase := func() *Config {
		return DefaultConfig([]TargetConfig{
			{ID: "t1", Provider: ProviderAgy, Env: EnvLocal, Binary: "agy", Enabled: true},
		})
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"nil config", nil},
		{"bad daily_at format", func(c *Config) { c.Schedule.DailyAt = "9:5" }},
		{"bad daily_at hour", func(c *Config) { c.Schedule.DailyAt = "24:00" }},
		{"bad daily_at min", func(c *Config) { c.Schedule.DailyAt = "12:60" }},
		{"bad schedule interval", func(c *Config) { c.Schedule.Interval = "nope" }},
		{"negative schedule interval", func(c *Config) { c.Schedule.Interval = "-5m" }},
		{"empty warmup prompt", func(c *Config) { c.Warmup.Prompt = "   " }},
		{"bad warmup timeout", func(c *Config) { c.Warmup.Timeout = "0s" }},
		{"empty target id", func(c *Config) { c.Targets[0].ID = "" }},
		{"duplicate target id", func(c *Config) {
			c.Targets = append(c.Targets, c.Targets[0])
		}},
		{"unknown provider", func(c *Config) { c.Targets[0].Provider = "openai" }},
		{"unknown env", func(c *Config) { c.Targets[0].Env = "docker" }},
		{"sudo missing user", func(c *Config) {
			c.Targets[0].Env = EnvSudo
			c.Targets[0].User = ""
		}},
		{"empty agy binary", func(c *Config) {
			c.Targets[0].Binary = ""
		}},
		{"bad check_interval", func(c *Config) {
			c.Targets[0].CheckInterval = "-1h"
		}},
		{"bad auto_update repo missing slash", func(c *Config) {
			c.AutoUpdate.Repo = "quota-wake"
		}},
		{"bad auto_update repo empty owner", func(c *Config) {
			c.AutoUpdate.Repo = "/quota-wake"
		}},
		{"bad auto_update check_interval", func(c *Config) {
			c.AutoUpdate.CheckInterval = "0s"
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cfg *Config
			if tc.mutate != nil {
				cfg = validBase()
				tc.mutate(cfg)
			}
			if err := Validate(cfg); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

func TestDefaultConfigPathForOS(t *testing.T) {
	pLinux := defaultConfigPathForOS("linux", "/home/alice", "", "")
	if pLinux != filepath.Join("/home/alice", ".config", "quota-wake", "config.yaml") {
		t.Fatalf("linux path = %q", pLinux)
	}

	pXDG := defaultConfigPathForOS("linux", "/home/alice", "/tmp/xdg", "")
	if pXDG != filepath.Join("/tmp/xdg", "quota-wake", "config.yaml") {
		t.Fatalf("xdg path = %q", pXDG)
	}

	pWin := defaultConfigPathForOS("windows", `C:\Users\alice`, "", `C:\Users\alice\AppData\Roaming`)
	if pWin != filepath.Join(`C:\Users\alice\AppData\Roaming`, "quota-wake", "config.yaml") {
		t.Fatalf("windows path = %q", pWin)
	}

	pWinFallback := defaultConfigPathForOS("windows", `C:\Users\alice`, "", "")
	if pWinFallback != filepath.Join(`C:\Users\alice`, "AppData", "Roaming", "quota-wake", "config.yaml") {
		t.Fatalf("windows fallback path = %q", pWinFallback)
	}
}

func TestTargetEffectiveOverrides(t *testing.T) {
	cfg := DefaultConfig([]TargetConfig{
		{
			ID:            "custom",
			Provider:      ProviderCodex,
			Env:           EnvLocal,
			Binary:        "codex",
			CheckInterval: "6h",
			Prompt:        "Say hi",
			Enabled:       true,
		},
	})
	if got := cfg.EffectiveCheckInterval(cfg.Targets[0]); got != 6*time.Hour {
		t.Fatalf("got %v, want 6h", got)
	}
	if got := cfg.EffectivePrompt(cfg.Targets[0]); got != "Say hi" {
		t.Fatalf("got %q, want %q", got, "Say hi")
	}
}

func TestAutoUpdateLoadDefaultsAndExplicitDisable(t *testing.T) {
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "legacy.yaml")
	legacyYAML := `version: 1
schedule:
  daily_at: "09:00"
warmup:
  prompt: "hi"
targets: []
`
	if err := os.WriteFile(legacyPath, []byte(legacyYAML), 0o600); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}
	legacyCfg, err := Load(legacyPath)
	if err != nil {
		t.Fatalf("Load legacy: %v", err)
	}
	if !legacyCfg.AutoUpdateEnabled() {
		t.Fatal("expected omitted auto_update.enabled to default true")
	}
	if legacyCfg.EffectiveAutoUpdateRepo() != DefaultAutoUpdateRepo {
		t.Fatalf("got repo %q, want %q", legacyCfg.EffectiveAutoUpdateRepo(), DefaultAutoUpdateRepo)
	}
	if legacyCfg.EffectiveAutoUpdateInterval() != 24*time.Hour {
		t.Fatalf("got interval %v, want 24h", legacyCfg.EffectiveAutoUpdateInterval())
	}

	disabledPath := filepath.Join(dir, "disabled.yaml")
	disabledYAML := `version: 1
schedule:
  daily_at: "09:00"
warmup:
  prompt: "hi"
auto_update:
  enabled: false
  repo: "example/custom"
  check_interval: "12h"
targets: []
`
	if err := os.WriteFile(disabledPath, []byte(disabledYAML), 0o600); err != nil {
		t.Fatalf("WriteFile disabled: %v", err)
	}
	disabledCfg, err := Load(disabledPath)
	if err != nil {
		t.Fatalf("Load disabled: %v", err)
	}
	if disabledCfg.AutoUpdateEnabled() {
		t.Fatal("expected explicit auto_update.enabled=false to stay false")
	}
	if disabledCfg.EffectiveAutoUpdateRepo() != "example/custom" {
		t.Fatalf("got repo %q", disabledCfg.EffectiveAutoUpdateRepo())
	}
	if disabledCfg.EffectiveAutoUpdateInterval() != 12*time.Hour {
		t.Fatalf("got interval %v, want 12h", disabledCfg.EffectiveAutoUpdateInterval())
	}
}
