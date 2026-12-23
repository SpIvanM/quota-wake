package provider

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SpIvanM/quota-wake/internal/config"
)

func TestBuildWarmupCommandEnvironments(t *testing.T) {
	t.Run("local sets Dir to localDir", func(t *testing.T) {
		tmp := t.TempDir()
		spec, err := BuildWarmupCommand(config.TargetConfig{
			ID:       "local-agy",
			Provider: config.ProviderAgy,
			Env:      config.EnvLocal,
			Home:     "/home/tester",
		}, "/usr/bin/agy", []string{"-p", "hi"}, tmp)
		if err != nil {
			t.Fatalf("BuildWarmupCommand: %v", err)
		}

		if spec.Dir != tmp {
			t.Fatalf("Dir = %q, want %q", spec.Dir, tmp)
		}
		if len(spec.Env) == 0 || !strings.Contains(strings.Join(spec.Env, " "), "HOME=/home/tester") {
			t.Fatalf("expected HOME in env, got %v", spec.Env)
		}
	})

	t.Run("sudo wraps with mktemp empty dir script", func(t *testing.T) {
		spec, err := BuildWarmupCommand(config.TargetConfig{
			ID:       "sudo-agy",
			Provider: config.ProviderAgy,
			Env:      config.EnvSudo,
			User:     "h",
			Home:     "/home/h",
		}, "/home/h/.local/bin/agy", []string{"-p", "hi"}, "")
		if err != nil {
			t.Fatalf("BuildWarmupCommand: %v", err)
		}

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
		spec, err := BuildWarmupCommand(config.TargetConfig{
			ID:       "wsl-codex",
			Provider: config.ProviderCodex,
			Env:      config.EnvWSL,
			Distro:   "Ubuntu",
			User:     "ivanm",
			Home:     "/home/ivanm",
		}, "codex", []string{"exec", "-s", "read-only"}, "")
		if err != nil {
			t.Fatalf("BuildWarmupCommand: %v", err)
		}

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

	t.Run("windows exe invokes directly with isolated Dir", func(t *testing.T) {
		tmp := t.TempDir()
		bin := "/mnt/c/Users/Alice Smith/AppData/Local/Programs/codex.exe"
		spec, err := BuildWarmupCommand(config.TargetConfig{
			ID:       "win-codex-exe",
			Provider: config.ProviderCodex,
			Env:      config.EnvWindows,
		}, bin, []string{"exec", "-s", "read-only"}, tmp)
		if err != nil {
			t.Fatalf("BuildWarmupCommand: %v", err)
		}
		if spec.Name != bin {
			t.Fatalf("expected direct .exe invocation %q, got %q", bin, spec.Name)
		}
		if spec.Dir != tmp {
			t.Fatalf("Dir = %q, want %q", spec.Dir, tmp)
		}
		joined := strings.Join(spec.Args, " ")
		if strings.Contains(joined, "%TEMP%") || strings.Contains(joined, "&&") {
			t.Fatalf("unexpected shell chaining in args: %q", joined)
		}
	})

	t.Run("windows cmd and bat use cmd.exe /d /c without chaining", func(t *testing.T) {
		tmp := t.TempDir()
		for _, bin := range []string{"/mnt/c/tools/codex.cmd", "/mnt/c/tools/codex.bat"} {
			spec, err := BuildWarmupCommand(config.TargetConfig{
				ID:       "win-codex-batch",
				Provider: config.ProviderCodex,
				Env:      config.EnvWindows,
			}, bin, []string{"exec", "-s", "read-only", "Say Hello!"}, tmp)
			if err != nil {
				t.Fatalf("BuildWarmupCommand(%s): %v", bin, err)
			}
			if spec.Name != "cmd.exe" {
				t.Fatalf("Name = %q, want cmd.exe", spec.Name)
			}
			if spec.Dir != tmp {
				t.Fatalf("Dir = %q, want %q", spec.Dir, tmp)
			}
			if len(spec.Args) < 3 || spec.Args[0] != "/d" || spec.Args[1] != "/c" {
				t.Fatalf("expected /d /c prefix, got %v", spec.Args)
			}
			joined := strings.Join(spec.Args, " ")
			if strings.Contains(joined, "cd /d") || strings.Contains(joined, "%TEMP%") || strings.Contains(joined, "&&") {
				t.Fatalf("unexpected chaining in args: %q", joined)
			}
			if runtime.GOOS != "windows" && !strings.HasPrefix(spec.Args[2], `C:\tools\`) {
				t.Fatalf("expected translated Windows path, got %q", spec.Args[2])
			}
		}
	})

	t.Run("windows cmd rejects metacharacters", func(t *testing.T) {
		tmp := t.TempDir()
		badArgs := []string{
			"hello & calc.exe",
			"hello | whoami",
			"hello < secret",
			"hello > out",
			"hello ^ world",
			"hello %TEMP%",
			`hello "quoted"`,
			"hello\rworld",
			"hello\nworld",
		}
		for _, bad := range badArgs {
			_, err := BuildWarmupCommand(config.TargetConfig{
				ID:       "win-cmd-inject",
				Provider: config.ProviderCodex,
				Env:      config.EnvWindows,
			}, "/mnt/c/tools/codex.cmd", []string{"exec", bad}, tmp)
			if err == nil {
				t.Errorf("expected error for dangerous cmd argument %q, got nil", bad)
			}
		}
	})
}

func TestWindowsTempBaseDirAndPathTranslation(t *testing.T) {
	root := t.TempDir()
	userTemp := filepath.Join(root, "Alice Smith", "AppData", "Local", "Temp")
	if err := os.MkdirAll(userTemp, 0o700); err != nil {
		t.Fatal(err)
	}
	publicTemp := filepath.Join(root, "Public", "AppData", "Local", "Temp")
	if err := os.MkdirAll(publicTemp, 0o700); err != nil {
		t.Fatal(err)
	}

	got := windowsTempBaseDirWithUsersRoot("/mnt/c/nonexistent/codex.exe", root)
	if got != userTemp {
		t.Fatalf("got %q, want %q (should skip Public)", got, userTemp)
	}

	if win := toWindowsPath("/mnt/c/Users/Alice Smith/AppData/Local/Temp/quota-wake-warmup-123"); win != `C:\Users\Alice Smith\AppData\Local\Temp\quota-wake-warmup-123` {
		t.Fatalf("unexpected Windows path: %q", win)
	}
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
