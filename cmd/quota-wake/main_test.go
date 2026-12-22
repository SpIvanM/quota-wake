package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SpIvanM/quota-wake/internal/config"
)

func TestCLIVersionAndInitDryRunAndOverwriteGuard(t *testing.T) {
	var out, errBuf bytes.Buffer
	if err := execute(context.Background(), []string{"version"}, &out, &errBuf); err != nil {
		t.Fatalf("version: %v", err)
	}
	if !strings.Contains(out.String(), "quota-wake") {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	out.Reset()
	if err := execute(context.Background(), []string{"init", "--dry-run", "--config", cfgPath}, &out, &errBuf); err != nil {
		t.Fatalf("init --dry-run: %v", err)
	}
	if !strings.Contains(out.String(), "agent_instructions:") {
		t.Fatalf("init --dry-run missing agent_instructions: %s", out.String())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("init --dry-run must not write file")
	}

	out.Reset()
	if err := execute(context.Background(), []string{"init", "--config", cfgPath}, &out, &errBuf); err != nil {
		t.Fatalf("init: %v", err)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load after init: %v", err)
	}
	if loaded.Warmup.Prompt != config.DefaultPrompt {
		t.Fatalf("unexpected prompt after init: %q", loaded.Warmup.Prompt)
	}

	// Second init without --force must fail.
	if err := execute(context.Background(), []string{"init", "--config", cfgPath}, &out, &errBuf); err == nil {
		t.Fatal("expected error when overwriting existing config without --force")
	}

	// With --force succeeds.
	if err := execute(context.Background(), []string{"init", "--force", "--config", cfgPath}, &out, &errBuf); err != nil {
		t.Fatalf("init --force: %v", err)
	}
}

func TestCLIUnknownCommand(t *testing.T) {
	var out, errBuf bytes.Buffer
	if err := execute(context.Background(), []string{"nope"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for unknown command")
	}
}

func TestCLISetupDryRunAndKeepConfigAndScheduleDryRun(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	var out, errBuf bytes.Buffer
	if err := execute(context.Background(), []string{"setup", "--dry-run", "--config", cfgPath}, &out, &errBuf); err != nil {
		t.Fatalf("setup --dry-run: %v (stderr=%s)", err, errBuf.String())
	}
	summary := out.String()
	for _, needle := range []string{cfgPath, "Targets", "Schedule"} {
		if !strings.Contains(summary, needle) {
			t.Errorf("setup --dry-run missing %q in:\n%s", needle, summary)
		}
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("setup --dry-run must not write config file")
	}

	// Create config first via init, then setup --keep-config --dry-run must succeed and keep it.
	out.Reset()
	if err := execute(context.Background(), []string{"init", "--config", cfgPath}, &out, &errBuf); err != nil {
		t.Fatalf("init: %v", err)
	}
	out.Reset()
	if err := execute(context.Background(), []string{"setup", "--keep-config", "--dry-run", "--config", cfgPath}, &out, &errBuf); err != nil {
		t.Fatalf("setup --keep-config --dry-run: %v", err)
	}
	if !strings.Contains(strings.ToLower(out.String()), "kept") {
		t.Errorf("expected kept config note, got:\n%s", out.String())
	}

	// schedule sync --dry-run
	out.Reset()
	if err := execute(context.Background(), []string{"schedule", "sync", "--dry-run", "--config", cfgPath}, &out, &errBuf); err != nil {
		t.Fatalf("schedule sync --dry-run: %v", err)
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Fatal("expected non-empty schedule sync --dry-run output")
	}

	// schedule uninstall --dry-run
	out.Reset()
	if err := execute(context.Background(), []string{"schedule", "uninstall", "--dry-run"}, &out, &errBuf); err != nil {
		t.Fatalf("schedule uninstall --dry-run: %v", err)
	}

	// schedule unknown subcommand fails.
	if err := execute(context.Background(), []string{"schedule", "bogus"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for unknown schedule subcommand")
	}
}

func TestCLIHelpAgent(t *testing.T) {
	var out, errBuf bytes.Buffer
	if err := execute(context.Background(), []string{"help-agent"}, &out, &errBuf); err != nil {
		t.Fatalf("help-agent: %v", err)
	}
	text := out.String()
	for _, needle := range []string{
		"config.yaml",
		"schedule.daily_at",
		"check_interval",
		"auto_update",
		"quota-wake schedule sync",
		"quota-wake self-update",
		"quota-wake run --dry-run",
	} {
		if !strings.Contains(text, needle) {
			t.Errorf("help-agent missing %q in:\n%s", needle, text)
		}
	}
}
