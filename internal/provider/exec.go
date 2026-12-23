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

// dangerousCmdChars lists cmd.exe metacharacters rejected when invoking .cmd/.bat wrappers.
const dangerousCmdChars = "&|<>^%\"\r\n"

// windowsTempBaseFunc resolves the Windows temp base directory when running from WSL.
// Overridable in unit tests.
var windowsTempBaseFunc = windowsTempBaseDir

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
	baseDir := ""
	if target.Env == config.EnvWindows && runtime.GOOS != "windows" {
		baseDir = windowsTempBaseFunc(target.Binary)
	}
	dir, err := os.MkdirTemp(baseDir, "quota-wake-warmup-*")
	if err != nil && baseDir != "" {
		dir, err = os.MkdirTemp("", "quota-wake-warmup-*")
	}
	if err != nil {
		return "", func() {}, fmt.Errorf("create warmup temp dir: %w", err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

func windowsTempBaseDir(binary string) string {
	return windowsTempBaseDirWithUsersRoot(binary, "/mnt/c/Users")
}

func windowsTempBaseDirWithUsersRoot(binary, usersRoot string) string {
	// Derive /mnt/<drive>/Users/<user>/AppData/Local/Temp from target.Binary when possible.
	if strings.HasPrefix(binary, "/mnt/") {
		parts := strings.Split(strings.TrimPrefix(binary, "/mnt/"), "/")
		if len(parts) >= 3 && len(parts[0]) == 1 && strings.EqualFold(parts[1], "Users") && parts[2] != "" {
			candidate := filepath.Join("/mnt", parts[0], parts[1], parts[2], "AppData", "Local", "Temp")
			if isDir(candidate) {
				return candidate
			}
		}
	}

	// Otherwise pick the first existing user Temp dir under usersRoot.
	if entries, err := os.ReadDir(usersRoot); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			switch strings.ToLower(entry.Name()) {
			case "public", "default", "default user", "all users":
				continue
			}
			candidate := filepath.Join(usersRoot, entry.Name(), "AppData", "Local", "Temp")
			if isDir(candidate) {
				return candidate
			}
		}
	}

	return os.TempDir()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isWindowsBatchFile(binary string) bool {
	lower := strings.ToLower(binary)
	return strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")
}

func validateCmdBatchArgs(winBinary string, args []string) error {
	if strings.ContainsAny(winBinary, dangerousCmdChars) {
		return fmt.Errorf("refusing to invoke .cmd/.bat wrapper: binary path contains disallowed cmd.exe metacharacter")
	}
	for _, arg := range args {
		if strings.ContainsAny(arg, dangerousCmdChars) {
			return fmt.Errorf("refusing to invoke .cmd/.bat wrapper: argument contains disallowed cmd.exe metacharacter")
		}
	}
	return nil
}

func isUnknownFlagError(combined string) bool {
	lower := strings.ToLower(combined)
	for _, marker := range []string{
		"unexpected argument",
		"unknown flag",
		"unrecognized",
		"unknown feature",
		"flag provided but not defined",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// BuildCommand wraps binary and args according to target.Env (local, sudo, wsl, windows).
func BuildCommand(target config.TargetConfig, binary string, args []string) (name string, fullArgs []string, env []string) {
	spec := buildCommandSpec(target, binary, args, "", false)
	return spec.Name, spec.Args, spec.Env
}

// BuildWarmupCommand wraps binary and args for isolated warmup execution inside an empty temp dir.
// For local and windows targets (including WSL->Windows), localDir is set as CmdSpec.Dir.
// For sudo and wsl targets, a POSIX shell wrapper creates and removes a fresh mktemp directory.
// For .cmd/.bat binaries, arguments are validated against cmd.exe metacharacters.
func BuildWarmupCommand(target config.TargetConfig, binary string, args []string, localDir string) (CmdSpec, error) {
	if (target.Env == config.EnvWindows || runtime.GOOS == "windows") && isWindowsBatchFile(binary) {
		winPath := binary
		if target.Env == config.EnvWindows && runtime.GOOS != "windows" {
			winPath = toWindowsPath(binary)
		}
		if err := validateCmdBatchArgs(winPath, args); err != nil {
			return CmdSpec{}, err
		}
	}
	return buildCommandSpec(target, binary, args, localDir, true), nil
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
		dir := ""
		if isolateDir {
			dir = localDir
		}
		if runtime.GOOS == "windows" {
			if isWindowsBatchFile(binary) {
				cmdArgs := append([]string{"/d", "/c", binary}, args...)
				return CmdSpec{Name: "cmd.exe", Args: cmdArgs, Dir: dir}
			}
			return CmdSpec{Name: binary, Args: args, Dir: dir}
		}
		if isWindowsBatchFile(binary) {
			// WSL interop invoking a Windows .cmd/.bat file via cmd.exe /d /c without shell chaining.
			winPath := toWindowsPath(binary)
			cmdArgs := append([]string{"/d", "/c", winPath}, args...)
			return CmdSpec{Name: "cmd.exe", Args: cmdArgs, Dir: dir}
		}
		return CmdSpec{Name: binary, Args: args, Dir: dir}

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
		if runtime.GOOS == "windows" && isWindowsBatchFile(binary) {
			cmdArgs := append([]string{"/d", "/c", binary}, args...)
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
