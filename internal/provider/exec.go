package provider

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/SpIvanM/quota-wake/internal/config"
)

// emptyDirPOSIXScript creates an isolated empty temp directory for the target user,
// runs the command inside it, and removes the directory on exit.
const emptyDirPOSIXScript = `d=$(mktemp -d /tmp/quota-wake-warmup.XXXXXX) || exit 1; trap 'rm -rf "$d"' EXIT HUP INT TERM; cd "$d" && "$@"`

// CmdSpec describes an external CLI invocation, including an optional working directory.
type CmdSpec struct {
	Name string
	Args []string
	Env  []string
	Dir  string
}

// CmdRunner abstracts external CLI execution for unit testing.
type CmdRunner interface {
	Run(ctx context.Context, name string, args []string, env []string) (stdout, stderr []byte, err error)
}

// SpecRunner is an optional extension of CmdRunner that honors CmdSpec fields such as Dir.
type SpecRunner interface {
	RunSpec(ctx context.Context, spec CmdSpec) (stdout, stderr []byte, err error)
}

// OSRunner executes real commands via os/exec.
type OSRunner struct{}

// Run executes name with args and optional extra env entries appended to os.Environ().
func (r OSRunner) Run(ctx context.Context, name string, args []string, env []string) ([]byte, []byte, error) {
	return r.RunSpec(ctx, CmdSpec{Name: name, Args: args, Env: env})
}

// RunSpec executes spec with optional extra env entries and working directory.
func (OSRunner) RunSpec(ctx context.Context, spec CmdSpec) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	if len(spec.Env) > 0 {
		cmd.Env = append(os.Environ(), spec.Env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func runSpec(ctx context.Context, runner CmdRunner, spec CmdSpec) ([]byte, []byte, error) {
	if sr, ok := runner.(SpecRunner); ok {
		return sr.RunSpec(ctx, spec)
	}
	return runner.Run(ctx, spec.Name, spec.Args, spec.Env)
}

func createLocalWarmupDir(target config.TargetConfig) (string, func(), error) {
	if target.Env == config.EnvSudo || target.Env == config.EnvWSL {
		return "", func() {}, nil
	}
	if target.Env == config.EnvWindows && runtime.GOOS != "windows" {
		return "", func() {}, nil
	}
	dir, err := os.MkdirTemp("", "quota-wake-warmup-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("create warmup temp dir: %w", err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// BuildCommand wraps binary and args according to target.Env (local, sudo, wsl, windows).
func BuildCommand(target config.TargetConfig, binary string, args []string) (name string, fullArgs []string, env []string) {
	spec := buildCommandSpec(target, binary, args, "", false)
	return spec.Name, spec.Args, spec.Env
}

// BuildWarmupCommand wraps binary and args for isolated warmup execution inside an empty temp dir.
// For local (and native Windows) targets, localDir is set as CmdSpec.Dir.
// For sudo and wsl targets, a POSIX shell wrapper creates and removes a fresh mktemp directory.
// For windows targets invoked from WSL, cmd.exe switches into %TEMP%.
func BuildWarmupCommand(target config.TargetConfig, binary string, args []string, localDir string) CmdSpec {
	return buildCommandSpec(target, binary, args, localDir, true)
}

func buildCommandSpec(target config.TargetConfig, binary string, args []string, localDir string, isolateDir bool) CmdSpec {
	switch target.Env {
	case config.EnvSudo:
		cmdArgs := []string{"-n", "-u", target.User, "--"}
		if target.Home != "" {
			cmdArgs = append(cmdArgs, "env",
				"HOME="+target.Home,
				"XDG_CONFIG_HOME="+filepath.Join(target.Home, ".config"),
			)
		}
		if isolateDir {
			cmdArgs = append(cmdArgs, "sh", "-c", emptyDirPOSIXScript, "_")
		}
		cmdArgs = append(cmdArgs, binary)
		cmdArgs = append(cmdArgs, args...)
		return CmdSpec{Name: "sudo", Args: cmdArgs}

	case config.EnvWSL:
		var cmdArgs []string
		if target.Distro != "" {
			cmdArgs = append(cmdArgs, "-d", target.Distro)
		}
		if target.User != "" {
			cmdArgs = append(cmdArgs, "-u", target.User)
		}
		cmdArgs = append(cmdArgs, "--")
		if target.Home != "" {
			cmdArgs = append(cmdArgs, "env",
				"HOME="+target.Home,
				"XDG_CONFIG_HOME="+filepath.Join(target.Home, ".config"),
			)
		}
		if isolateDir {
			cmdArgs = append(cmdArgs, "sh", "-c", emptyDirPOSIXScript, "_")
		}
		cmdArgs = append(cmdArgs, binary)
		cmdArgs = append(cmdArgs, args...)
		return CmdSpec{Name: "wsl.exe", Args: cmdArgs}

	case config.EnvWindows:
		if runtime.GOOS == "windows" {
			dir := ""
			if isolateDir {
				dir = localDir
			}
			if strings.HasSuffix(strings.ToLower(binary), ".cmd") {
				cmdArgs := append([]string{"/c", binary}, args...)
				return CmdSpec{Name: "cmd.exe", Args: cmdArgs, Dir: dir}
			}
			return CmdSpec{Name: binary, Args: args, Dir: dir}
		}
		if isolateDir {
			winPath := toWindowsPath(binary)
			cmdArgs := append([]string{"/c", "cd", "/d", "%TEMP%", "&&", winPath}, args...)
			return CmdSpec{Name: "cmd.exe", Args: cmdArgs}
		}
		if strings.HasSuffix(strings.ToLower(binary), ".cmd") {
			// WSL interop invoking a Windows .cmd file via cmd.exe /c with Windows path.
			winPath := toWindowsPath(binary)
			cmdArgs := append([]string{"/c", winPath}, args...)
			return CmdSpec{Name: "cmd.exe", Args: cmdArgs}
		}
		return CmdSpec{Name: binary, Args: args}

	default:
		var env []string
		if target.Home != "" {
			env = []string{
				"HOME=" + target.Home,
				"XDG_CONFIG_HOME=" + filepath.Join(target.Home, ".config"),
			}
		}
		dir := ""
		if isolateDir {
			dir = localDir
		}
		if runtime.GOOS == "windows" && strings.HasSuffix(strings.ToLower(binary), ".cmd") {
			cmdArgs := append([]string{"/c", binary}, args...)
			return CmdSpec{Name: "cmd.exe", Args: cmdArgs, Env: env, Dir: dir}
		}
		return CmdSpec{Name: binary, Args: args, Env: env, Dir: dir}
	}
}

func toWindowsPath(path string) string {
	// Convert /mnt/<drive>/rest -> <DRIVE>:\rest for cmd.exe interop from WSL.
	if strings.HasPrefix(path, "/mnt/") && len(path) >= 7 && path[6] == '/' {
		drive := strings.ToUpper(string(path[5]))
		rest := strings.ReplaceAll(path[7:], "/", `\`)
		return fmt.Sprintf(`%s:\%s`, drive, rest)
	}
	return path
}
