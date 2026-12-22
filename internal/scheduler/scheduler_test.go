package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SpIvanM/quota-wake/internal/config"
)

type recordedCmd struct {
	stdin string
	name  string
	args  []string
}

type fakeEnv struct {
	files map[string]string
	cmds  []recordedCmd
	exec  func(ctx context.Context, stdin, name string, args ...string) ([]byte, error)
}

func newFakeEnv() *fakeEnv {
	return &fakeEnv{files: map[string]string{}}
}

func (f *fakeEnv) ReadFile(path string) ([]byte, error) {
	v, ok := f.files[path]
	if !ok {
		return nil, errors.New("not found")
	}
	return []byte(v), nil
}

func (f *fakeEnv) WriteFile(path string, data []byte, _ uint32) error {
	f.files[path] = string(data)
	return nil
}

func (f *fakeEnv) Remove(path string) error {
	if _, ok := f.files[path]; !ok {
		return errors.New("not found")
	}
	delete(f.files, path)
	return nil
}

func (f *fakeEnv) Exists(path string) bool {
	_, ok := f.files[path]
	return ok
}

func (f *fakeEnv) Exec(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
	f.cmds = append(f.cmds, recordedCmd{stdin: stdin, name: name, args: append([]string(nil), args...)})
	if f.exec != nil {
		return f.exec(ctx, stdin, name, args...)
	}
	return nil, nil
}

func boolPtr(v bool) *bool { return &v }

func TestSystemdSyncDryRunAndApplyAndUninstall(t *testing.T) {
	env := newFakeEnv()
	opts := Options{
		GOOS:       "linux",
		HomeDir:    "/home/ivanm",
		BinaryPath: "/home/ivanm/.local/bin/quota-wake",
		ConfigPath: "/home/ivanm/.config/quota-wake/config.yaml",
		Schedule:   config.ScheduleConfig{DailyAt: "08:30"},
		AutoUpdate: config.AutoUpdateConfig{Enabled: boolPtr(true), CheckInterval: "24h"},
		DryRun:     true,
		HasSystemd: boolPtr(true),
		FS:         env,
		Exec:       env.Exec,
	}

	res, err := New(opts).Sync(context.Background())
	if err != nil {
		t.Fatalf("dry-run Sync: %v", err)
	}
	if res.Backend != BackendSystemd {
		t.Fatalf("backend = %q, want %q", res.Backend, BackendSystemd)
	}
	if len(env.files) != 0 || len(env.cmds) != 0 {
		t.Fatalf("dry-run must not mutate FS or run commands: files=%d cmds=%d", len(env.files), len(env.cmds))
	}
	var serviceContent, timerContent, updateTimerContent string
	for _, f := range res.Files {
		switch filepath.Base(f.Path) {
		case "quota-wake.service":
			serviceContent = f.Content
		case "quota-wake.timer":
			timerContent = f.Content
		case "quota-wake-update.timer":
			updateTimerContent = f.Content
		}
	}
	if !strings.Contains(serviceContent, `ExecStart="/home/ivanm/.local/bin/quota-wake" run --config "/home/ivanm/.config/quota-wake/config.yaml"`) {
		t.Fatalf("unexpected service ExecStart:\n%s", serviceContent)
	}
	if !strings.Contains(timerContent, "OnCalendar=*-*-* 08:30:00") {
		t.Fatalf("unexpected timer schedule:\n%s", timerContent)
	}
	if !strings.Contains(updateTimerContent, "OnCalendar=daily") {
		t.Fatalf("unexpected update timer:\n%s", updateTimerContent)
	}
	if res.NextRun != "daily at 08:30" {
		t.Fatalf("NextRun = %q, want %q", res.NextRun, "daily at 08:30")
	}

	// Real sync writes units and invokes systemctl --user daemon-reload & enable --now.
	opts.DryRun = false
	res, err = New(opts).Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(env.files) != 4 {
		t.Fatalf("expected 4 systemd unit files, got %d: %+v", len(env.files), env.files)
	}
	if !hasCmd(env.cmds, "systemctl", "--user", "daemon-reload") {
		t.Fatalf("missing daemon-reload: %+v", env.cmds)
	}
	if !hasCmd(env.cmds, "systemctl", "--user", "enable", "--now", "quota-wake.timer") {
		t.Fatalf("missing enable quota-wake.timer: %+v", env.cmds)
	}
	if !hasCmd(env.cmds, "systemctl", "--user", "enable", "--now", "quota-wake-update.timer") {
		t.Fatalf("missing enable quota-wake-update.timer: %+v", env.cmds)
	}

	// Re-sync with auto_update disabled removes update units.
	env.cmds = nil
	opts.AutoUpdate = config.AutoUpdateConfig{Enabled: boolPtr(false)}
	if _, err := New(opts).Sync(context.Background()); err != nil {
		t.Fatalf("Sync auto_update=false: %v", err)
	}
	if len(env.files) != 2 {
		t.Fatalf("expected 2 unit files after disabling auto_update, got %d", len(env.files))
	}
	if !hasCmd(env.cmds, "systemctl", "--user", "disable", "--now", "quota-wake-update.timer") {
		t.Fatalf("missing disable quota-wake-update.timer: %+v", env.cmds)
	}

	// Status reports installed & active.
	env.exec = func(_ context.Context, _ string, name string, args ...string) ([]byte, error) {
		if name == "systemctl" && slices.Contains(args, "is-active") {
			return []byte("active\n"), nil
		}
		return nil, nil
	}
	st, err := New(opts).Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Installed || !st.Active {
		t.Fatalf("expected installed+active, got %+v", st)
	}

	// Uninstall removes remaining units.
	env.cmds = nil
	if _, err := New(opts).Uninstall(context.Background()); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(env.files) != 0 {
		t.Fatalf("expected 0 unit files after uninstall, got %+v", env.files)
	}
}

func TestSystemdIntervalSchedule(t *testing.T) {
	env := newFakeEnv()
	res, err := New(Options{
		GOOS:       "linux",
		HomeDir:    "/home/ivanm",
		BinaryPath: "/usr/local/bin/quota-wake",
		ConfigPath: "/home/ivanm/.config/quota-wake/config.yaml",
		Schedule:   config.ScheduleConfig{Interval: "6h"},
		AutoUpdate: config.AutoUpdateConfig{Enabled: boolPtr(false)},
		DryRun:     true,
		HasSystemd: boolPtr(true),
		FS:         env,
		Exec:       env.Exec,
	}).Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	var timer string
	for _, f := range res.Files {
		if filepath.Base(f.Path) == "quota-wake.timer" {
			timer = f.Content
		}
	}
	if !strings.Contains(timer, "OnUnitActiveSec=6h") {
		t.Fatalf("expected OnUnitActiveSec=6h, got:\n%s", timer)
	}
	if res.NextRun != "every 6h" {
		t.Fatalf("NextRun = %q, want %q", res.NextRun, "every 6h")
	}
}

func TestCronFallbackIdempotentSyncAndUninstall(t *testing.T) {
	existing := "0 * * * * /usr/bin/backup.sh\n"
	env := newFakeEnv()
	env.exec = func(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
		if name == "crontab" && len(args) == 1 && args[0] == "-l" {
			return []byte(existing), nil
		}
		if name == "crontab" && len(args) == 1 && args[0] == "-" {
			existing = stdin
			return nil, nil
		}
		return nil, nil
	}

	opts := Options{
		GOOS:       "linux",
		HomeDir:    "/home/ivanm",
		BinaryPath: "/home/ivanm/.local/bin/quota-wake",
		ConfigPath: "/home/ivanm/.config/quota-wake/config.yaml",
		Schedule:   config.ScheduleConfig{Interval: "6h"},
		AutoUpdate: config.AutoUpdateConfig{Enabled: boolPtr(true), CheckInterval: "24h"},
		HasSystemd: boolPtr(false),
		FS:         env,
		Exec:       env.Exec,
	}

	res, err := New(opts).Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync cron: %v", err)
	}
	if res.Backend != BackendCron {
		t.Fatalf("backend = %q, want %q", res.Backend, BackendCron)
	}
	if !strings.Contains(existing, "/usr/bin/backup.sh") {
		t.Fatalf("unrelated cron entry lost:\n%s", existing)
	}
	if !strings.Contains(existing, "0 */6 * * *") {
		t.Fatalf("missing 6h cron line:\n%s", existing)
	}
	if !strings.Contains(existing, "self-update") {
		t.Fatalf("missing auto-update cron line:\n%s", existing)
	}

	// Second sync must be idempotent (single managed block).
	if _, err := New(opts).Sync(context.Background()); err != nil {
		t.Fatalf("second Sync cron: %v", err)
	}
	if got := strings.Count(existing, cronMarkerStart); got != 1 {
		t.Fatalf("expected exactly 1 managed block, got %d:\n%s", got, existing)
	}

	st, err := New(opts).Status(context.Background())
	if err != nil {
		t.Fatalf("Status cron: %v", err)
	}
	if !st.Installed || !st.Active {
		t.Fatalf("expected installed+active cron, got %+v", st)
	}

	if _, err := New(opts).Uninstall(context.Background()); err != nil {
		t.Fatalf("Uninstall cron: %v", err)
	}
	if strings.Contains(existing, cronMarkerStart) {
		t.Fatalf("managed block still present after uninstall:\n%s", existing)
	}
	if !strings.Contains(existing, "/usr/bin/backup.sh") {
		t.Fatalf("unrelated cron entry lost after uninstall:\n%s", existing)
	}
}

func TestWindowsSchtasksArgs(t *testing.T) {
	env := newFakeEnv()
	opts := Options{
		GOOS:       "windows",
		HomeDir:    `C:\Users\ivanm`,
		BinaryPath: `C:\Users\ivanm\AppData\Local\Programs\quota-wake\quota-wake.exe`,
		ConfigPath: `C:\Users\ivanm\AppData\Roaming\quota-wake\config.yaml`,
		Schedule:   config.ScheduleConfig{DailyAt: "09:15"},
		AutoUpdate: config.AutoUpdateConfig{Enabled: boolPtr(true), CheckInterval: "24h"},
		DryRun:     true,
		FS:         env,
		Exec:       env.Exec,
	}

	res, err := New(opts).Sync(context.Background())
	if err != nil {
		t.Fatalf("windows dry-run Sync: %v", err)
	}
	if res.Backend != BackendSchtasks {
		t.Fatalf("backend = %q, want %q", res.Backend, BackendSchtasks)
	}
	if len(env.cmds) != 0 {
		t.Fatalf("dry-run must not invoke schtasks")
	}
	if len(res.Commands) != 2 {
		t.Fatalf("expected 2 schtasks commands (run + update), got %+v", res.Commands)
	}
	runArgs := strings.Join(res.Commands[0].Args, " ")
	for _, want := range []string{"/Create", "/F", "/TN quota-wake", "/SC DAILY", "/ST 09:15"} {
		if !strings.Contains(runArgs, want) {
			t.Fatalf("schtasks run args missing %q: %s", want, runArgs)
		}
	}
	updArgs := strings.Join(res.Commands[1].Args, " ")
	if !strings.Contains(updArgs, "/TN quota-wake-update") {
		t.Fatalf("schtasks update args missing task name: %s", updArgs)
	}
}

func TestMacOSLaunchdPlist(t *testing.T) {
	env := newFakeEnv()
	res, err := New(Options{
		GOOS:       "darwin",
		HomeDir:    "/Users/ivanm",
		BinaryPath: "/Users/ivanm/.local/bin/quota-wake",
		ConfigPath: "/Users/ivanm/.config/quota-wake/config.yaml",
		Schedule:   config.ScheduleConfig{DailyAt: "07:45"},
		AutoUpdate: config.AutoUpdateConfig{Enabled: boolPtr(true), CheckInterval: "12h"},
		DryRun:     true,
		FS:         env,
		Exec:       env.Exec,
	}).Sync(context.Background())
	if err != nil {
		t.Fatalf("darwin dry-run Sync: %v", err)
	}
	if res.Backend != BackendLaunchd {
		t.Fatalf("backend = %q, want %q", res.Backend, BackendLaunchd)
	}
	var mainPlist, updPlist string
	for _, f := range res.Files {
		if strings.HasSuffix(f.Path, "io.github.spivanm.quota-wake.plist") {
			mainPlist = f.Content
		}
		if strings.HasSuffix(f.Path, "io.github.spivanm.quota-wake-update.plist") {
			updPlist = f.Content
		}
	}
	if !strings.Contains(mainPlist, "<string>io.github.spivanm.quota-wake</string>") {
		t.Fatalf("plist missing label:\n%s", mainPlist)
	}
	if !strings.Contains(mainPlist, "<key>Hour</key><integer>7</integer>") ||
		!strings.Contains(mainPlist, "<key>Minute</key><integer>45</integer>") {
		t.Fatalf("plist missing StartCalendarInterval 07:45:\n%s", mainPlist)
	}
	if !strings.Contains(updPlist, "<key>StartInterval</key><integer>43200</integer>") {
		t.Fatalf("update plist missing 12h StartInterval:\n%s", updPlist)
	}
}

func hasCmd(cmds []recordedCmd, name string, args ...string) bool {
	for _, c := range cmds {
		if c.name == name && slices.Equal(c.args, args) {
			return true
		}
	}
	return false
}
