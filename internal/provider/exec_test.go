package provider

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/SpIvanM/quota-wake/internal/config"
)

func TestBuildWarmupCommandEnvironments(t *testing.T) {
	t.Run("local sets Dir to localDir", func(t *testing.T) {
		tmp := t.TempDir()
		spec := BuildWarmupCommand(config.TargetConfig{
			ID:       "local-agy",
			Provider: config.ProviderAgy,
			Env:      config.EnvLocal,
			Home:     "/home/tester",
		}, "/usr/bin/agy", []string{"-p", "hi"}, tmp)

		if spec.Dir != tmp {
			t.Fatalf("Dir = %q, want %q", spec.Dir, tmp)
		}
		if len(spec.Env) == 0 || !strings.Contains(strings.Join(spec.Env, " "), "HOME=/home/tester") {
			t.Fatalf("expected HOME in env, got %v", spec.Env)
		}
	})

	t.Run("sudo wraps with mktemp empty dir script", func(t *testing.T) {
		spec := BuildWarmupCommand(config.TargetConfig{
			ID:       "sudo-agy",
			Provider: config.ProviderAgy,
			Env:      config.EnvSudo,
			User:     "h",
			Home:     "/home/h",
		}, "/home/h/.local/bin/agy", []string{"-p", "hi"}, "")

		if spec.Name != "sudo" {
			t.Fatalf("Name = %q, want sudo", spec.Name)
		}
		joined := strings.Join(spec.Args, " ")
		for _, want := range []string{"-n -u h --", "env HOME=/home/h", "sh -c", "mktemp -d", `cd "$d"`, "_", "/home/h/.local/bin/agy -p hi"} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected %q in args %q", want, joined)
			}
		}
	})

	t.Run("wsl wraps with mktemp empty dir script", func(t *testing.T) {
		spec := BuildWarmupCommand(config.TargetConfig{
			ID:       "wsl-codex",
			Provider: config.ProviderCodex,
			Env:      config.EnvWSL,
			Distro:   "Ubuntu",
			User:     "ivanm",
			Home:     "/home/ivanm",
		}, "codex", []string{"exec", "-s", "read-only"}, "")

		if spec.Name != "wsl.exe" {
			t.Fatalf("Name = %q, want wsl.exe", spec.Name)
		}
		joined := strings.Join(spec.Args, " ")
		for _, want := range []string{"-d Ubuntu", "-u ivanm", "--", "sh -c", "mktemp -d", `cd "$d"`, "_", "codex exec -s read-only"} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected %q in args %q", want, joined)
			}
		}
	})

	t.Run("windows target uses temp dir", func(t *testing.T) {
		tmp := t.TempDir()
		spec := BuildWarmupCommand(config.TargetConfig{
			ID:       "win-codex",
			Provider: config.ProviderCodex,
			Env:      config.EnvWindows,
		}, "/mnt/c/tools/codex.cmd", []string{"exec", "-s", "read-only"}, tmp)

		if runtime.GOOS == "windows" {
			if spec.Dir != tmp {
				t.Fatalf("Dir = %q, want %q", spec.Dir, tmp)
			}
			return
		}
		if spec.Name != "cmd.exe" {
			t.Fatalf("Name = %q, want cmd.exe", spec.Name)
		}
		joined := strings.Join(spec.Args, " ")
		for _, want := range []string{"/c cd /d %TEMP% &&", `C:\tools\codex.cmd`, "exec -s read-only"} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected %q in args %q", want, joined)
			}
		}
	})
}

func TestOSRunnerRunSpecUsesDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses pwd on POSIX")
	}
	tmp := t.TempDir()
	stdout, stderr, err := (OSRunner{}).RunSpec(context.Background(), CmdSpec{
		Name: "pwd",
		Dir:  tmp,
	})
	if err != nil {
		t.Fatalf("RunSpec pwd failed: %v (stderr=%s)", err, stderr)
	}
	got := strings.TrimSpace(string(stdout))
	if got != tmp {
		t.Fatalf("pwd = %q, want %q", got, tmp)
	}
	if _, err := os.Stat(tmp); err != nil {
		t.Fatalf("temp dir should still exist during test: %v", err)
	}
}
