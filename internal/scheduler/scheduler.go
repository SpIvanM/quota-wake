// Package scheduler manages idempotent OS-level scheduled execution for quota-wake
// across systemd user units, crontab fallback, Windows Task Scheduler, and macOS LaunchAgents.
package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
)

const (
	// BackendSystemd uses systemd user units and timers on Linux/WSL.
	BackendSystemd = "systemd"
	// BackendCron uses the user crontab as a fallback when systemd user session is unavailable.
	BackendCron = "cron"
	// BackendSchtasks uses Windows Task Scheduler (schtasks.exe).
	BackendSchtasks = "schtasks"
	// BackendLaunchd uses macOS LaunchAgents plist files.
	BackendLaunchd = "launchd"

	systemdServiceName       = "quota-wake.service"
	systemdTimerName         = "quota-wake.timer"
	systemdUpdateServiceName = "quota-wake-update.service"
	systemdUpdateTimerName   = "quota-wake-update.timer"

	launchdLabel       = "io.github.spivanm.quota-wake"
	launchdUpdateLabel = "io.github.spivanm.quota-wake-update"

	schtasksName       = "quota-wake"
	schtasksUpdateName = "quota-wake-update"

	cronMarkerStart = "# quota-wake:start"
	cronMarkerEnd   = "# quota-wake:end"
)

// FS abstracts file operations for scheduler unit/plist generation and testing.
type FS interface {
	ReadFile(path string) ([]byte, error)
	WriteFile(path string, data []byte, perm uint32) error
	Remove(path string) error
	Exists(path string) bool
}

// ExecFunc executes an external command with optional stdin content.
type ExecFunc func(ctx context.Context, stdin, name string, args ...string) ([]byte, error)

// Options configures a scheduler Manager.
type Options struct {
	GOOS       string
	HomeDir    string
	BinaryPath string
	ConfigPath string
	Schedule   config.ScheduleConfig
	AutoUpdate config.AutoUpdateConfig
	DryRun     bool
	HasSystemd *bool
	FS         FS
	Exec       ExecFunc
}

// FileAction describes a unit/plist file written or removed (or planned in dry-run mode).
type FileAction struct {
	Path    string
	Action  string
	Content string
}

// CommandAction describes an OS scheduler command executed (or planned in dry-run mode).
type CommandAction struct {
	Name   string
	Args   []string
	Output string
}

// Result reports the outcome of a Sync or Uninstall call.
type Result struct {
	Backend  string
	DryRun   bool
	Files    []FileAction
	Commands []CommandAction
	Summary  string
	NextRun  string
}

// StatusInfo describes the current OS scheduler state.
type StatusInfo struct {
	Backend   string
	Installed bool
	Active    bool
	Details   string
	Files     []string
	NextRun   string
}

// Manager performs idempotent Sync, Uninstall, and Status operations.
type Manager struct {
	opts Options
}

type osFS struct{}

func (osFS) ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func (osFS) WriteFile(path string, data []byte, perm uint32) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create dir %s: %w", filepath.Dir(path), err)
	}
	return os.WriteFile(path, data, os.FileMode(perm))
}

func (osFS) Remove(path string) error {
	return os.Remove(path)
}

func (osFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func defaultExec(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.Bytes(), err
}

// New creates a Manager with OS defaults applied to unset options.
func New(opts Options) *Manager {
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.HomeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.HomeDir = h
		}
	}
	if opts.BinaryPath == "" {
		if exe, err := os.Executable(); err == nil {
			opts.BinaryPath = exe
		} else {
			opts.BinaryPath = "quota-wake"
		}
	}
	if opts.ConfigPath == "" {
		if p, err := config.DefaultConfigPath(); err == nil {
			opts.ConfigPath = p
		}
	}
	if opts.FS == nil {
		opts.FS = osFS{}
	}
	if opts.Exec == nil {
		opts.Exec = defaultExec
	}
	return &Manager{opts: opts}
}

// Sync idempotently installs or updates the OS schedule matching opts.Schedule and opts.AutoUpdate.
func (m *Manager) Sync(ctx context.Context) (Result, error) {
	backend := m.detectBackend(ctx)
	nextRun := DescribeNextRun(m.opts.Schedule)
	switch backend {
	case BackendSystemd:
		return m.syncSystemd(ctx, nextRun)
	case BackendCron:
		return m.syncCron(ctx, nextRun)
	case BackendSchtasks:
		return m.syncSchtasks(ctx, nextRun)
	case BackendLaunchd:
		return m.syncLaunchd(ctx, nextRun)
	default:
		return Result{}, fmt.Errorf("scheduler: unsupported backend %q", backend)
	}
}

// Uninstall removes quota-wake scheduler entries cleanly.
func (m *Manager) Uninstall(ctx context.Context) (Result, error) {
	backend := m.detectBackend(ctx)
	switch backend {
	case BackendSystemd:
		return m.uninstallSystemd(ctx)
	case BackendCron:
		return m.uninstallCron(ctx)
	case BackendSchtasks:
		return m.uninstallSchtasks(ctx)
	case BackendLaunchd:
		return m.uninstallLaunchd(ctx)
	default:
		return Result{}, fmt.Errorf("scheduler: unsupported backend %q", backend)
	}
}

// Status inspects whether the OS scheduler entries are installed and active.
func (m *Manager) Status(ctx context.Context) (StatusInfo, error) {
	backend := m.detectBackend(ctx)
	nextRun := DescribeNextRun(m.opts.Schedule)
	switch backend {
	case BackendSystemd:
		return m.statusSystemd(ctx, nextRun)
	case BackendCron:
		return m.statusCron(ctx, nextRun)
	case BackendSchtasks:
		return m.statusSchtasks(ctx, nextRun)
	case BackendLaunchd:
		return m.statusLaunchd(ctx, nextRun)
	default:
		return StatusInfo{}, fmt.Errorf("scheduler: unsupported backend %q", backend)
	}
}

// DescribeNextRun returns a concise human-readable description of the configured schedule.
func DescribeNextRun(sched config.ScheduleConfig) string {
	if strings.TrimSpace(sched.Interval) != "" {
		return "every " + strings.TrimSpace(sched.Interval)
	}
	daily := strings.TrimSpace(sched.DailyAt)
	if daily == "" {
		daily = config.DefaultDailyAt
	}
	return "daily at " + daily
}

func (m *Manager) detectBackend(ctx context.Context) string {
	switch m.opts.GOOS {
	case "windows":
		return BackendSchtasks
	case "darwin":
		return BackendLaunchd
	default:
		if m.opts.HasSystemd != nil {
			if *m.opts.HasSystemd {
				return BackendSystemd
			}
			return BackendCron
		}
		if _, err := exec.LookPath("systemctl"); err != nil {
			return BackendCron
		}
		if _, err := m.opts.Exec(ctx, "", "systemctl", "--user", "show-environment"); err != nil {
			return BackendCron
		}
		return BackendSystemd
	}
}

func (m *Manager) autoUpdateEnabled() bool {
	if m.opts.AutoUpdate.Enabled == nil {
		return true
	}
	return *m.opts.AutoUpdate.Enabled
}

func (m *Manager) autoUpdateInterval() time.Duration {
	if raw := strings.TrimSpace(m.opts.AutoUpdate.CheckInterval); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return 24 * time.Hour
}

func (m *Manager) systemdUnitDir() string {
	return filepath.Join(m.opts.HomeDir, ".config", "systemd", "user")
}

func (m *Manager) launchdDir() string {
	return filepath.Join(m.opts.HomeDir, "Library", "LaunchAgents")
}

func (m *Manager) syncSystemd(ctx context.Context, nextRun string) (Result, error) {
	unitDir := m.systemdUnitDir()
	res := Result{
		Backend: BackendSystemd,
		DryRun:  m.opts.DryRun,
		NextRun: nextRun,
	}

	servicePath := filepath.Join(unitDir, systemdServiceName)
	timerPath := filepath.Join(unitDir, systemdTimerName)
	updServicePath := filepath.Join(unitDir, systemdUpdateServiceName)
	updTimerPath := filepath.Join(unitDir, systemdUpdateTimerName)

	runExec := fmt.Sprintf("%s run --config %s", quoteSystemdArg(m.opts.BinaryPath), quoteSystemdArg(m.opts.ConfigPath))
	serviceContent := fmt.Sprintf(`[Unit]
Description=quota-wake quota check and 100%%-only warmup
After=network-online.target

[Service]
Type=oneshot
Environment="PATH=%%h/.local/bin:/usr/local/bin:/usr/bin:/bin"
ExecStart=%s
`, runExec)

	timerTrigger, err := systemdTimerTrigger(m.opts.Schedule)
	if err != nil {
		return res, fmt.Errorf("scheduler: systemd timer: %w", err)
	}
	timerContent := fmt.Sprintf(`[Unit]
Description=Run quota-wake on schedule

[Timer]
%s
Persistent=true
Unit=%s

[Install]
WantedBy=timers.target
`, timerTrigger, systemdServiceName)

	res.Files = append(res.Files,
		FileAction{Path: servicePath, Action: "write", Content: serviceContent},
		FileAction{Path: timerPath, Action: "write", Content: timerContent},
	)

	updateEnabled := m.autoUpdateEnabled()
	if updateEnabled {
		updExec := fmt.Sprintf("%s self-update", quoteSystemdArg(m.opts.BinaryPath))
		updServiceContent := fmt.Sprintf(`[Unit]
Description=quota-wake automatic self-update
After=network-online.target

[Service]
Type=oneshot
ExecStart=%s
`, updExec)
		updTrigger := systemdIntervalTrigger(m.autoUpdateInterval())
		updTimerContent := fmt.Sprintf(`[Unit]
Description=Check for quota-wake updates

[Timer]
%s
Persistent=true
Unit=%s

[Install]
WantedBy=timers.target
`, updTrigger, systemdUpdateServiceName)
		res.Files = append(res.Files,
			FileAction{Path: updServicePath, Action: "write", Content: updServiceContent},
			FileAction{Path: updTimerPath, Action: "write", Content: updTimerContent},
		)
	} else {
		res.Files = append(res.Files,
			FileAction{Path: updServicePath, Action: "remove"},
			FileAction{Path: updTimerPath, Action: "remove"},
		)
	}

	res.Commands = append(res.Commands,
		CommandAction{Name: "systemctl", Args: []string{"--user", "daemon-reload"}},
		CommandAction{Name: "systemctl", Args: []string{"--user", "enable", "--now", systemdTimerName}},
	)
	if updateEnabled {
		res.Commands = append(res.Commands, CommandAction{Name: "systemctl", Args: []string{"--user", "enable", "--now", systemdUpdateTimerName}})
	} else {
		res.Commands = append(res.Commands, CommandAction{Name: "systemctl", Args: []string{"--user", "disable", "--now", systemdUpdateTimerName}})
	}

	if m.opts.DryRun {
		res.Summary = fmt.Sprintf("would configure systemd user timer (%s)", nextRun)
		return res, nil
	}

	if !updateEnabled {
		// Best-effort disable before removing update unit files.
		_, _ = m.opts.Exec(ctx, "", "systemctl", "--user", "disable", "--now", systemdUpdateTimerName)
	}

	for _, f := range res.Files {
		if f.Action == "write" {
			if err := m.opts.FS.WriteFile(f.Path, []byte(f.Content), 0o600); err != nil {
				return res, fmt.Errorf("scheduler: write %s: %w", f.Path, err)
			}
		} else if f.Action == "remove" && m.opts.FS.Exists(f.Path) {
			if err := m.opts.FS.Remove(f.Path); err != nil {
				return res, fmt.Errorf("scheduler: remove %s: %w", f.Path, err)
			}
		}
	}

	for i := range res.Commands {
		cmd := &res.Commands[i]
		out, err := m.opts.Exec(ctx, "", cmd.Name, cmd.Args...)
		cmd.Output = strings.TrimSpace(string(out))
		if err != nil {
			// Ignore disable failure when update timer was never installed.
			if !updateEnabled && len(cmd.Args) >= 4 && cmd.Args[1] == "disable" {
				continue
			}
			return res, fmt.Errorf("scheduler: %s %s: %w (%s)", cmd.Name, strings.Join(cmd.Args, " "), err, cmd.Output)
		}
	}

	res.Summary = fmt.Sprintf("systemd user timer active (%s)", nextRun)
	return res, nil
}

func (m *Manager) uninstallSystemd(ctx context.Context) (Result, error) {
	unitDir := m.systemdUnitDir()
	res := Result{
		Backend: BackendSystemd,
		DryRun:  m.opts.DryRun,
		Files: []FileAction{
			{Path: filepath.Join(unitDir, systemdTimerName), Action: "remove"},
			{Path: filepath.Join(unitDir, systemdServiceName), Action: "remove"},
			{Path: filepath.Join(unitDir, systemdUpdateTimerName), Action: "remove"},
			{Path: filepath.Join(unitDir, systemdUpdateServiceName), Action: "remove"},
		},
		Commands: []CommandAction{
			{Name: "systemctl", Args: []string{"--user", "disable", "--now", systemdTimerName}},
			{Name: "systemctl", Args: []string{"--user", "disable", "--now", systemdUpdateTimerName}},
			{Name: "systemctl", Args: []string{"--user", "daemon-reload"}},
		},
	}

	if m.opts.DryRun {
		res.Summary = "would remove systemd user units"
		return res, nil
	}

	for i := range res.Commands {
		cmd := &res.Commands[i]
		out, err := m.opts.Exec(ctx, "", cmd.Name, cmd.Args...)
		cmd.Output = strings.TrimSpace(string(out))
		if err != nil && len(cmd.Args) >= 2 && cmd.Args[1] == "disable" {
			continue
		}
		if err != nil && len(cmd.Args) >= 2 && cmd.Args[1] == "daemon-reload" {
			return res, fmt.Errorf("scheduler: daemon-reload: %w", err)
		}
	}
	for _, f := range res.Files {
		if m.opts.FS.Exists(f.Path) {
			if err := m.opts.FS.Remove(f.Path); err != nil {
				return res, fmt.Errorf("scheduler: remove %s: %w", f.Path, err)
			}
		}
	}
	res.Summary = "systemd user units removed"
	return res, nil
}

func (m *Manager) statusSystemd(ctx context.Context, nextRun string) (StatusInfo, error) {
	unitDir := m.systemdUnitDir()
	servicePath := filepath.Join(unitDir, systemdServiceName)
	timerPath := filepath.Join(unitDir, systemdTimerName)
	info := StatusInfo{
		Backend: BackendSystemd,
		NextRun: nextRun,
	}
	if m.opts.FS.Exists(servicePath) {
		info.Files = append(info.Files, servicePath)
	}
	if m.opts.FS.Exists(timerPath) {
		info.Files = append(info.Files, timerPath)
	}
	updTimer := filepath.Join(unitDir, systemdUpdateTimerName)
	if m.opts.FS.Exists(updTimer) {
		info.Files = append(info.Files, updTimer)
	}
	info.Installed = m.opts.FS.Exists(servicePath) && m.opts.FS.Exists(timerPath)
	if !info.Installed {
		info.Details = "systemd user units not installed"
		return info, nil
	}

	out, err := m.opts.Exec(ctx, "", "systemctl", "--user", "is-active", systemdTimerName)
	state := strings.TrimSpace(string(out))
	if err == nil && state == "active" {
		info.Active = true
		info.Details = "quota-wake.timer is active"
		return info, nil
	}
	if state == "" {
		state = "inactive"
	}
	info.Details = "quota-wake.timer is " + state
	return info, nil
}

func (m *Manager) syncCron(ctx context.Context, nextRun string) (Result, error) {
	res := Result{
		Backend: BackendCron,
		DryRun:  m.opts.DryRun,
		NextRun: nextRun,
	}

	expr, err := cronExpression(m.opts.Schedule)
	if err != nil {
		return res, fmt.Errorf("scheduler: cron expression: %w", err)
	}

	lines := []string{
		cronMarkerStart,
		fmt.Sprintf("%s %s run --config %s", expr, quoteShellArg(m.opts.BinaryPath), quoteShellArg(m.opts.ConfigPath)),
	}
	if m.autoUpdateEnabled() {
		updExpr := cronExprFromInterval(m.autoUpdateInterval(), 4, 15)
		lines = append(lines, fmt.Sprintf("%s %s self-update", updExpr, quoteShellArg(m.opts.BinaryPath)))
	}
	lines = append(lines, cronMarkerEnd)
	block := strings.Join(lines, "\n")

	res.Files = append(res.Files, FileAction{
		Path:    "crontab",
		Action:  "merge",
		Content: block + "\n",
	})
	res.Commands = append(res.Commands, CommandAction{Name: "crontab", Args: []string{"-"}})

	if m.opts.DryRun {
		res.Summary = fmt.Sprintf("would update user crontab (%s)", nextRun)
		return res, nil
	}

	existing := m.readCrontab(ctx)
	updated := replaceCronBlock(existing, block)
	out, err := m.opts.Exec(ctx, updated, "crontab", "-")
	res.Commands[0].Output = strings.TrimSpace(string(out))
	if err != nil {
		return res, fmt.Errorf("scheduler: install crontab: %w (%s)", err, res.Commands[0].Output)
	}

	res.Summary = fmt.Sprintf("user crontab updated (%s)", nextRun)
	return res, nil
}

func (m *Manager) uninstallCron(ctx context.Context) (Result, error) {
	res := Result{
		Backend: BackendCron,
		DryRun:  m.opts.DryRun,
		Commands: []CommandAction{
			{Name: "crontab", Args: []string{"-"}},
		},
	}
	if m.opts.DryRun {
		res.Summary = "would remove quota-wake entries from user crontab"
		return res, nil
	}
	existing := m.readCrontab(ctx)
	updated := replaceCronBlock(existing, "")
	if updated == existing {
		res.Summary = "no quota-wake entries found in user crontab"
		return res, nil
	}
	out, err := m.opts.Exec(ctx, updated, "crontab", "-")
	res.Commands[0].Output = strings.TrimSpace(string(out))
	if err != nil {
		return res, fmt.Errorf("scheduler: update crontab: %w", err)
	}
	res.Summary = "removed quota-wake entries from user crontab"
	return res, nil
}

func (m *Manager) statusCron(ctx context.Context, nextRun string) (StatusInfo, error) {
	existing := m.readCrontab(ctx)
	installed := strings.Contains(existing, cronMarkerStart) && strings.Contains(existing, cronMarkerEnd)
	info := StatusInfo{
		Backend:   BackendCron,
		Installed: installed,
		Active:    installed,
		NextRun:   nextRun,
	}
	if installed {
		info.Details = "managed block present in user crontab"
	} else {
		info.Details = "not installed in user crontab"
	}
	return info, nil
}

func (m *Manager) readCrontab(ctx context.Context) string {
	out, err := m.opts.Exec(ctx, "", "crontab", "-l")
	if err != nil {
		// "no crontab for <user>" returns non-zero on Linux/macOS; treat as empty.
		return ""
	}
	return string(out)
}

func replaceCronBlock(existing, block string) string {
	normalized := strings.ReplaceAll(existing, "\r\n", "\n")
	var kept []string
	inBlock := false
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == cronMarkerStart {
			inBlock = true
			continue
		}
		if trimmed == cronMarkerEnd {
			inBlock = false
			continue
		}
		if !inBlock {
			kept = append(kept, line)
		}
	}
	// Trim trailing blank lines cleanly.
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	if block != "" {
		kept = append(kept, block)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n") + "\n"
}

func (m *Manager) syncSchtasks(ctx context.Context, nextRun string) (Result, error) {
	res := Result{
		Backend: BackendSchtasks,
		DryRun:  m.opts.DryRun,
		NextRun: nextRun,
	}

	runTR := fmt.Sprintf(`"%s" run --config "%s"`, m.opts.BinaryPath, m.opts.ConfigPath)
	schedArgs, err := schtasksScheduleArgs(m.opts.Schedule)
	if err != nil {
		return res, fmt.Errorf("scheduler: schtasks: %w", err)
	}
	createRun := append([]string{"/Create", "/F", "/TN", schtasksName, "/TR", runTR}, schedArgs...)
	res.Commands = append(res.Commands, CommandAction{Name: "schtasks", Args: createRun})

	updateEnabled := m.autoUpdateEnabled()
	if updateEnabled {
		updTR := fmt.Sprintf(`"%s" self-update`, m.opts.BinaryPath)
		updArgs := schtasksIntervalArgs(m.autoUpdateInterval(), "04:15")
		createUpd := append([]string{"/Create", "/F", "/TN", schtasksUpdateName, "/TR", updTR}, updArgs...)
		res.Commands = append(res.Commands, CommandAction{Name: "schtasks", Args: createUpd})
	} else {
		res.Commands = append(res.Commands, CommandAction{Name: "schtasks", Args: []string{"/Delete", "/F", "/TN", schtasksUpdateName}})
	}

	if m.opts.DryRun {
		res.Summary = fmt.Sprintf("would register Windows Task Scheduler task %q (%s)", schtasksName, nextRun)
		return res, nil
	}

	for i := range res.Commands {
		cmd := &res.Commands[i]
		out, err := m.opts.Exec(ctx, "", cmd.Name, cmd.Args...)
		cmd.Output = strings.TrimSpace(string(out))
		if err != nil {
			if !updateEnabled && len(cmd.Args) > 0 && cmd.Args[0] == "/Delete" {
				continue
			}
			return res, fmt.Errorf("scheduler: schtasks %s: %w (%s)", strings.Join(cmd.Args, " "), err, cmd.Output)
		}
	}

	res.Summary = fmt.Sprintf("Windows scheduled task %q active (%s)", schtasksName, nextRun)
	return res, nil
}

func (m *Manager) uninstallSchtasks(ctx context.Context) (Result, error) {
	res := Result{
		Backend: BackendSchtasks,
		DryRun:  m.opts.DryRun,
		Commands: []CommandAction{
			{Name: "schtasks", Args: []string{"/Delete", "/F", "/TN", schtasksName}},
			{Name: "schtasks", Args: []string{"/Delete", "/F", "/TN", schtasksUpdateName}},
		},
	}
	if m.opts.DryRun {
		res.Summary = "would delete Windows scheduled tasks"
		return res, nil
	}
	for i := range res.Commands {
		cmd := &res.Commands[i]
		out, _ := m.opts.Exec(ctx, "", cmd.Name, cmd.Args...)
		cmd.Output = strings.TrimSpace(string(out))
	}
	res.Summary = "Windows scheduled tasks removed"
	return res, nil
}

func (m *Manager) statusSchtasks(ctx context.Context, nextRun string) (StatusInfo, error) {
	info := StatusInfo{
		Backend: BackendSchtasks,
		NextRun: nextRun,
	}
	out, err := m.opts.Exec(ctx, "", "schtasks", "/Query", "/TN", schtasksName, "/FO", "LIST")
	if err != nil {
		info.Details = "scheduled task not installed"
		return info, nil //nolint:nilerr // missing task is reported as Installed=false rather than a hard error
	}
	info.Installed = true
	text := string(out)
	info.Active = !strings.Contains(strings.ToLower(text), "disabled")
	info.Details = strings.TrimSpace(text)
	return info, nil
}

func (m *Manager) syncLaunchd(ctx context.Context, nextRun string) (Result, error) {
	dir := m.launchdDir()
	res := Result{
		Backend: BackendLaunchd,
		DryRun:  m.opts.DryRun,
		NextRun: nextRun,
	}

	mainPlist := filepath.Join(dir, launchdLabel+".plist")
	updPlist := filepath.Join(dir, launchdUpdateLabel+".plist")

	trigger, err := launchdTriggerXML(m.opts.Schedule)
	if err != nil {
		return res, fmt.Errorf("scheduler: launchd: %w", err)
	}
	mainContent := renderLaunchdPlist(launchdLabel, []string{m.opts.BinaryPath, "run", "--config", m.opts.ConfigPath}, trigger)
	res.Files = append(res.Files, FileAction{Path: mainPlist, Action: "write", Content: mainContent})
	res.Commands = append(res.Commands,
		CommandAction{Name: "launchctl", Args: []string{"unload", mainPlist}},
		CommandAction{Name: "launchctl", Args: []string{"load", "-w", mainPlist}},
	)

	updateEnabled := m.autoUpdateEnabled()
	if updateEnabled {
		updTrigger := fmt.Sprintf("  <key>StartInterval</key><integer>%d</integer>", int(m.autoUpdateInterval().Seconds()))
		updContent := renderLaunchdPlist(launchdUpdateLabel, []string{m.opts.BinaryPath, "self-update"}, updTrigger)
		res.Files = append(res.Files, FileAction{Path: updPlist, Action: "write", Content: updContent})
		res.Commands = append(res.Commands,
			CommandAction{Name: "launchctl", Args: []string{"unload", updPlist}},
			CommandAction{Name: "launchctl", Args: []string{"load", "-w", updPlist}},
		)
	} else {
		res.Files = append(res.Files, FileAction{Path: updPlist, Action: "remove"})
		res.Commands = append(res.Commands, CommandAction{Name: "launchctl", Args: []string{"unload", updPlist}})
	}

	if m.opts.DryRun {
		res.Summary = fmt.Sprintf("would install LaunchAgent %s (%s)", launchdLabel, nextRun)
		return res, nil
	}

	for _, f := range res.Files {
		if f.Action == "write" {
			if err := m.opts.FS.WriteFile(f.Path, []byte(f.Content), 0o600); err != nil {
				return res, fmt.Errorf("scheduler: write %s: %w", f.Path, err)
			}
		} else if f.Action == "remove" && m.opts.FS.Exists(f.Path) {
			if err := m.opts.FS.Remove(f.Path); err != nil {
				return res, fmt.Errorf("scheduler: remove %s: %w", f.Path, err)
			}
		}
	}
	for i := range res.Commands {
		cmd := &res.Commands[i]
		out, err := m.opts.Exec(ctx, "", cmd.Name, cmd.Args...)
		cmd.Output = strings.TrimSpace(string(out))
		if err != nil && len(cmd.Args) > 0 && cmd.Args[0] == "unload" {
			continue
		}
		if err != nil {
			return res, fmt.Errorf("scheduler: %s %s: %w (%s)", cmd.Name, strings.Join(cmd.Args, " "), err, cmd.Output)
		}
	}

	res.Summary = fmt.Sprintf("LaunchAgent %s loaded (%s)", launchdLabel, nextRun)
	return res, nil
}

func (m *Manager) uninstallLaunchd(ctx context.Context) (Result, error) {
	dir := m.launchdDir()
	mainPlist := filepath.Join(dir, launchdLabel+".plist")
	updPlist := filepath.Join(dir, launchdUpdateLabel+".plist")
	res := Result{
		Backend: BackendLaunchd,
		DryRun:  m.opts.DryRun,
		Files: []FileAction{
			{Path: mainPlist, Action: "remove"},
			{Path: updPlist, Action: "remove"},
		},
		Commands: []CommandAction{
			{Name: "launchctl", Args: []string{"unload", mainPlist}},
			{Name: "launchctl", Args: []string{"unload", updPlist}},
		},
	}
	if m.opts.DryRun {
		res.Summary = "would unload and remove LaunchAgents"
		return res, nil
	}
	for i := range res.Commands {
		cmd := &res.Commands[i]
		out, _ := m.opts.Exec(ctx, "", cmd.Name, cmd.Args...)
		cmd.Output = strings.TrimSpace(string(out))
	}
	for _, f := range res.Files {
		if m.opts.FS.Exists(f.Path) {
			if err := m.opts.FS.Remove(f.Path); err != nil {
				return res, fmt.Errorf("scheduler: remove %s: %w", f.Path, err)
			}
		}
	}
	res.Summary = "LaunchAgents removed"
	return res, nil
}

func (m *Manager) statusLaunchd(ctx context.Context, nextRun string) (StatusInfo, error) {
	mainPlist := filepath.Join(m.launchdDir(), launchdLabel+".plist")
	info := StatusInfo{
		Backend: BackendLaunchd,
		NextRun: nextRun,
	}
	if m.opts.FS.Exists(mainPlist) {
		info.Installed = true
		info.Files = append(info.Files, mainPlist)
	}
	if !info.Installed {
		info.Details = "LaunchAgent plist not installed"
		return info, nil
	}
	out, err := m.opts.Exec(ctx, "", "launchctl", "list", launchdLabel)
	if err == nil {
		info.Active = true
		info.Details = "LaunchAgent loaded"
		if s := strings.TrimSpace(string(out)); s != "" {
			info.Details = "LaunchAgent loaded: " + s
		}
		return info, nil
	}
	info.Details = "LaunchAgent plist present but not loaded"
	return info, nil
}

func parseDailyAt(raw string) (int, int, error) {
	if strings.TrimSpace(raw) == "" {
		raw = config.DefaultDailyAt
	}
	if len(raw) != 5 || raw[2] != ':' {
		return 0, 0, fmt.Errorf("invalid daily_at %q (want HH:MM)", raw)
	}
	hh, err := strconv.Atoi(raw[:2])
	if err != nil || hh < 0 || hh > 23 {
		return 0, 0, fmt.Errorf("invalid hour in %q", raw)
	}
	mm, err := strconv.Atoi(raw[3:])
	if err != nil || mm < 0 || mm > 59 {
		return 0, 0, fmt.Errorf("invalid minute in %q", raw)
	}
	return hh, mm, nil
}

func systemdTimerTrigger(sched config.ScheduleConfig) (string, error) {
	if raw := strings.TrimSpace(sched.Interval); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return "", fmt.Errorf("invalid interval %q", raw)
		}
		return systemdIntervalTrigger(d), nil
	}
	hh, mm, err := parseDailyAt(sched.DailyAt)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("OnCalendar=*-*-* %02d:%02d:00", hh, mm), nil
}

func systemdIntervalTrigger(d time.Duration) string {
	if d == 24*time.Hour {
		return "OnCalendar=daily\nRandomizedDelaySec=10m"
	}
	return fmt.Sprintf("OnBootSec=5min\nOnUnitActiveSec=%s", formatSystemdDuration(d))
}

func formatSystemdDuration(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	secs := int(d / time.Second)
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("%ds", secs)
}

func cronExpression(sched config.ScheduleConfig) (string, error) {
	if raw := strings.TrimSpace(sched.Interval); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return "", fmt.Errorf("invalid interval %q", raw)
		}
		hh, mm := 9, 0
		if strings.TrimSpace(sched.DailyAt) != "" {
			if ph, pm, pErr := parseDailyAt(sched.DailyAt); pErr == nil {
				hh, mm = ph, pm
			}
		}
		return cronExprFromInterval(d, hh, mm), nil
	}
	hh, mm, err := parseDailyAt(sched.DailyAt)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d %d * * *", mm, hh), nil
}

func cronExprFromInterval(d time.Duration, defaultHour, defaultMinute int) string {
	if d >= 24*time.Hour {
		return fmt.Sprintf("%d %d * * *", defaultMinute, defaultHour)
	}
	if d >= time.Hour && d%time.Hour == 0 {
		hours := int(d / time.Hour)
		if 24%hours == 0 {
			return fmt.Sprintf("0 */%d * * *", hours)
		}
		return fmt.Sprintf("0 */%d * * *", hours)
	}
	mins := int(d / time.Minute)
	if mins < 1 {
		mins = 1
	}
	if mins < 60 && 60%mins == 0 {
		return fmt.Sprintf("*/%d * * * *", mins)
	}
	return "0 * * * *"
}

func schtasksScheduleArgs(sched config.ScheduleConfig) ([]string, error) {
	if raw := strings.TrimSpace(sched.Interval); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("invalid interval %q", raw)
		}
		startTime := sched.DailyAt
		if strings.TrimSpace(startTime) == "" {
			startTime = config.DefaultDailyAt
		}
		if _, _, err := parseDailyAt(startTime); err != nil {
			return nil, err
		}
		return schtasksIntervalArgs(d, startTime), nil
	}
	hh, mm, err := parseDailyAt(sched.DailyAt)
	if err != nil {
		return nil, err
	}
	return []string{"/SC", "DAILY", "/ST", fmt.Sprintf("%02d:%02d", hh, mm)}, nil
}

func schtasksIntervalArgs(d time.Duration, startTime string) []string {
	if d >= 24*time.Hour {
		days := int(d / (24 * time.Hour))
		if days <= 1 {
			return []string{"/SC", "DAILY", "/ST", startTime}
		}
		return []string{"/SC", "DAILY", "/MO", strconv.Itoa(days), "/ST", startTime}
	}
	if d >= time.Hour && d%time.Hour == 0 {
		return []string{"/SC", "HOURLY", "/MO", strconv.Itoa(int(d / time.Hour)), "/ST", startTime}
	}
	mins := int(d / time.Minute)
	if mins < 1 {
		mins = 1
	}
	return []string{"/SC", "MINUTE", "/MO", strconv.Itoa(mins)}
}

func launchdTriggerXML(sched config.ScheduleConfig) (string, error) {
	if raw := strings.TrimSpace(sched.Interval); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return "", fmt.Errorf("invalid interval %q", raw)
		}
		secs := int(d / time.Second)
		if secs < 1 {
			secs = 1
		}
		return fmt.Sprintf("  <key>StartInterval</key><integer>%d</integer>", secs), nil
	}
	hh, mm, err := parseDailyAt(sched.DailyAt)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("  <key>StartCalendarInterval</key>\n  <dict>\n    <key>Hour</key><integer>%d</integer>\n    <key>Minute</key><integer>%d</integer>\n  </dict>", hh, mm), nil
}

func renderLaunchdPlist(label string, programArgs []string, triggerXML string) string {
	var argsBuf strings.Builder
	for _, a := range programArgs {
		fmt.Fprintf(&argsBuf, "    <string>%s</string>\n", html.EscapeString(a))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
%s
  <key>RunAtLoad</key>
  <false/>
</dict>
</plist>
`, html.EscapeString(label), argsBuf.String(), triggerXML)
}

func quoteSystemdArg(arg string) string {
	escaped := strings.ReplaceAll(arg, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

func quoteShellArg(arg string) string {
	if arg == "" {
		return "''"
	}
	if !strings.ContainsAny(arg, " \t\n'\"\\$`") {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// ErrUnsupportedPlatform is returned when an unsupported OS is requested explicitly.
var ErrUnsupportedPlatform = errors.New("scheduler: unsupported platform")
