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
