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

// CmdRunner abstracts external CLI execution for unit testing.
type CmdRunner interface {
	Run(ctx context.Context, name string, args []string, env []string) (stdout, stderr []byte, err error)
}

// OSRunner executes real commands via os/exec.
type OSRunner struct{}

// Run executes name with args and optional extra env entries appended to os.Environ().
func (OSRunner) Run(ctx context.Context, name string, args []string, env []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// BuildCommand wraps binary and args according to target.Env (local, sudo, wsl, windows).
func BuildCommand(target config.TargetConfig, binary string, args []string) (name string, fullArgs []string, env []string) {
	switch target.Env {
	case config.EnvSudo:
		cmdArgs := []string{"-n", "-u", target.User, "--"}
		if target.Home != "" {
			cmdArgs = append(cmdArgs, "env",
				"HOME="+target.Home,
				"XDG_CONFIG_HOME="+filepath.Join(target.Home, ".config"),
			)
		}
		cmdArgs = append(cmdArgs, binary)
		cmdArgs = append(cmdArgs, args...)
		return "sudo", cmdArgs, nil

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
		cmdArgs = append(cmdArgs, binary)
		cmdArgs = append(cmdArgs, args...)
		return "wsl.exe", cmdArgs, nil

	case config.EnvWindows:
		if runtime.GOOS == "windows" && strings.HasSuffix(strings.ToLower(binary), ".cmd") {
			cmdArgs := append([]string{"/c", binary}, args...)
			return "cmd.exe", cmdArgs, nil
		}
		if strings.HasSuffix(strings.ToLower(binary), ".cmd") && runtime.GOOS != "windows" {
			// WSL interop invoking a Windows .cmd file via cmd.exe /c with Windows path.
			winPath := toWindowsPath(binary)
			cmdArgs := append([]string{"/c", winPath}, args...)
			return "cmd.exe", cmdArgs, nil
		}
		return binary, args, nil

	default:
		if target.Home != "" {
			env = []string{
				"HOME=" + target.Home,
				"XDG_CONFIG_HOME=" + filepath.Join(target.Home, ".config"),
			}
		}
		if runtime.GOOS == "windows" && strings.HasSuffix(strings.ToLower(binary), ".cmd") {
			cmdArgs := append([]string{"/c", binary}, args...)
			return "cmd.exe", cmdArgs, env
		}
		return binary, args, env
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
