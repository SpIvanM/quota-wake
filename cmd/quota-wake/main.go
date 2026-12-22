// Command quota-wake checks AI CLI quotas and triggers minimal warmups strictly at 100%.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"

	"github.com/SpIvanM/quota-wake/internal/config"
	"github.com/SpIvanM/quota-wake/internal/discovery"
	"github.com/SpIvanM/quota-wake/internal/runner"
	"github.com/SpIvanM/quota-wake/internal/scheduler"
	"github.com/SpIvanM/quota-wake/internal/updater"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := execute(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "quota-wake: %v\n", err)
		os.Exit(1)
	}
}

func execute(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("missing command")
	}

	switch args[0] {
	case "setup":
		return cmdSetup(ctx, args[1:], stdout, stderr)
	case "scan":
		return cmdScan(ctx, args[1:], stdout, stderr)
	case "init":
		return cmdInit(ctx, args[1:], stdout, stderr)
	case "status":
		return cmdStatus(ctx, args[1:], stdout, stderr)
	case "run":
		return cmdRun(ctx, args[1:], stdout, stderr)
	case "schedule":
		return cmdSchedule(ctx, args[1:], stdout, stderr)
	case "self-update":
		return cmdSelfUpdate(ctx, args[1:], stdout, stderr)
	case "help-agent":
		return cmdHelpAgent(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		_, err := fmt.Fprintf(stdout, "quota-wake %s (commit %s, built %s)\n", version, commit, date)
		return err
	case "help", "--help", "-h":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `Usage: quota-wake <command> [flags]

Commands:
  setup        Scan environment, write config.yaml, and activate OS scheduler
  scan         Discover local, sudo, WSL, and Windows CLI targets
  init         Scan environment and generate config.yaml with agent instructions
  status       Show live quota status without triggering warmups
  run          Check quotas sequentially and warm up targets strictly at 100%
  schedule     Manage OS scheduler entries (sync, status, uninstall)
  self-update  Check or install the latest release from GitHub Releases
  help-agent   Print compact machine-readable guidance for AI agents
  version      Print version information`)
}

func cmdScan(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output discovered targets as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	targets, err := discovery.Scan(ctx, discovery.Options{})
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(targets)
	}

	if len(targets) == 0 {
		_, err := fmt.Fprintln(stdout, "No agy or codex targets discovered.")
		return err
	}

	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "ID\tPROVIDER\tENV\tUSER\tDISTRO\tBINARY"); err != nil {
		return err
	}
	for _, t := range targets {
		u, d := t.User, t.Distro
		if u == "" {
			u = "-"
		}
		if d == "" {
			d = "-"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Provider, t.Env, u, d, t.Binary); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func cmdInit(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	force := fs.Bool("force", false, "overwrite existing config.yaml")
	dryRun := fs.Bool("dry-run", false, "print generated YAML without writing file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	path, err := resolveConfigPath(*cfgPath)
	if err != nil {
		return err
	}

	if !*dryRun && !*force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("config already exists at %s (use --force to overwrite)", path)
		}
	}

	targets, err := discovery.Scan(ctx, discovery.Options{})
	if err != nil {
		return err
	}
	cfg := config.DefaultConfig(targets)

	if *dryRun {
		data, err := config.MarshalWithComments(cfg)
		if err != nil {
			return err
		}
		_, err = stdout.Write(data)
		return err
	}

	if err := config.Save(path, cfg); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Wrote %s (%d targets discovered)\n", path, len(cfg.Targets))
	return err
}

func cmdStatus(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	target := fs.String("target", "", "filter to a single target ID")
	asJSON := fs.Bool("json", false, "output status as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	path, err := resolveConfigPath(*cfgPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}

	r := runner.New(cfg, config.DefaultStatePath(path), config.DefaultLockPath(path), nil)
	report, err := r.Status(ctx, *target)
	if err != nil {
		return err
	}
	if err := renderReport(stdout, report, *asJSON); err != nil {
		return err
	}
	if report.HasErrors {
		return errors.New("one or more targets returned errors")
	}
	return nil
}

func cmdRun(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	dryRun := fs.Bool("dry-run", false, "simulate warmups without invoking LLMs or saving state")
	force := fs.Bool("force", false, "ignore per-target check_interval")
	target := fs.String("target", "", "filter to a single target ID")
	asJSON := fs.Bool("json", false, "output run report as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	path, err := resolveConfigPath(*cfgPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}

	r := runner.New(cfg, config.DefaultStatePath(path), config.DefaultLockPath(path), nil)
	report, err := r.Run(ctx, runner.Options{
		DryRun:       *dryRun,
		Force:        *force,
		TargetFilter: *target,
	})
	if err != nil {
		return err
	}
	if err := renderReport(stdout, report, *asJSON); err != nil {
		return err
	}
	if report.HasErrors {
		return errors.New("one or more targets returned errors")
	}
	return nil
}

func cmdSetup(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	force := fs.Bool("force", false, "overwrite existing config.yaml")
	keepConfig := fs.Bool("keep-config", false, "keep existing config.yaml and only sync scheduler")
	dryRun := fs.Bool("dry-run", false, "preview config and scheduler actions without mutating system")
	if err := fs.Parse(args); err != nil {
		return err
	}

	path, err := resolveConfigPath(*cfgPath)
	if err != nil {
		return err
	}

	_, statErr := os.Stat(path)
	configExists := statErr == nil

	var cfg *config.Config
	configAction := "kept"
	switch {
	case *keepConfig:
		cfg, err = config.Load(path)
		if err != nil {
			return fmt.Errorf("setup --keep-config: %w", err)
		}
	case configExists && !*force:
		cfg, err = config.Load(path)
		if err != nil {
			return fmt.Errorf("setup: load existing config: %w", err)
		}
	default:
		targets, scanErr := discovery.Scan(ctx, discovery.Options{})
		if scanErr != nil {
			return scanErr
		}
		cfg = config.DefaultConfig(targets)
		if *dryRun {
			configAction = "would write"
		} else {
			if saveErr := config.Save(path, cfg); saveErr != nil {
				return saveErr
			}
			if configExists {
				configAction = "overwrote"
			} else {
				configAction = "wrote"
			}
		}
	}

	mgr := scheduler.New(scheduler.Options{
		ConfigPath: path,
		Schedule:   cfg.Schedule,
		AutoUpdate: cfg.AutoUpdate,
		DryRun:     *dryRun,
	})
	res, err := mgr.Sync(ctx)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(stdout, "Config: %s (%s)\n", path, configAction)
	_, _ = fmt.Fprintf(stdout, "Targets: %d\n", len(cfg.Targets))
	for _, t := range cfg.Targets {
		state := "enabled"
		if !t.Enabled {
			state = "disabled"
		}
		_, _ = fmt.Fprintf(stdout, "  - %s (%s/%s, %s)\n", t.ID, t.Provider, t.Env, state)
	}
	_, _ = fmt.Fprintf(stdout, "Schedule: %s via %s (%s)\n", res.NextRun, res.Backend, res.Summary)
	if *dryRun {
		writeSchedulerDryRun(stdout, res)
	}
	return nil
}

func cmdSchedule(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: quota-wake schedule <sync|status|uninstall> [--config path] [--dry-run]")
	}
	sub := args[0]
	fs := flag.NewFlagSet("schedule "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	dryRun := fs.Bool("dry-run", false, "preview scheduler changes without mutating OS")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	path, err := resolveConfigPath(*cfgPath)
	if err != nil {
		return err
	}

	var schedCfg config.ScheduleConfig
	var updCfg config.AutoUpdateConfig
	switch sub {
	case "sync":
		cfg, loadErr := config.Load(path)
		if loadErr != nil {
			return loadErr
		}
		schedCfg = cfg.Schedule
		updCfg = cfg.AutoUpdate
	case "status", "uninstall":
		if cfg, loadErr := config.Load(path); loadErr == nil {
			schedCfg = cfg.Schedule
			updCfg = cfg.AutoUpdate
		}
	default:
		return fmt.Errorf("unknown schedule subcommand %q (want sync, status, or uninstall)", sub)
	}

	mgr := scheduler.New(scheduler.Options{
		ConfigPath: path,
		Schedule:   schedCfg,
		AutoUpdate: updCfg,
		DryRun:     *dryRun,
	})

	switch sub {
	case "sync":
		res, err := mgr.Sync(ctx)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Schedule (%s): %s\n", res.Backend, res.Summary)
		if *dryRun {
			writeSchedulerDryRun(stdout, res)
		}
		return nil
	case "status":
		st, err := mgr.Status(ctx)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Backend: %s\nInstalled: %v\nActive: %v\nSchedule: %s\nDetails: %s\n",
			st.Backend, st.Installed, st.Active, st.NextRun, st.Details)
		return nil
	case "uninstall":
		res, err := mgr.Uninstall(ctx)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Schedule (%s): %s\n", res.Backend, res.Summary)
		if *dryRun {
			writeSchedulerDryRun(stdout, res)
		}
		return nil
	default:
		return fmt.Errorf("unknown schedule subcommand %q", sub)
	}
}

func writeSchedulerDryRun(w io.Writer, res scheduler.Result) {
	for _, f := range res.Files {
		_, _ = fmt.Fprintf(w, "\n[%s] %s\n", f.Action, f.Path)
		if f.Content != "" {
			_, _ = io.WriteString(w, f.Content)
		}
	}
	for _, c := range res.Commands {
		_, _ = fmt.Fprintf(w, "[cmd] %s", c.Name)
		for _, a := range c.Args {
			_, _ = fmt.Fprintf(w, " %q", a)
		}
		_, _ = fmt.Fprintln(w)
	}
}

func cmdSelfUpdate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("self-update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	checkOnly := fs.Bool("check", false, "check for updates without downloading or replacing binary")
	targetVersion := fs.String("version", "", "install a specific release tag (e.g. v0.2.0)")
	repoOverride := fs.String("repo", "", "GitHub owner/repo override")
	if err := fs.Parse(args); err != nil {
		return err
	}

	repo := *repoOverride
	if repo == "" {
		repo = config.DefaultAutoUpdateRepo
		if path, err := resolveConfigPath(*cfgPath); err == nil {
			if cfg, err := config.Load(path); err == nil {
				repo = cfg.EffectiveAutoUpdateRepo()
			}
		}
	}

	res, err := updater.Run(ctx, updater.Options{
		Repo:           repo,
		CurrentVersion: version,
		TargetVersion:  *targetVersion,
		CheckOnly:      *checkOnly,
	})
	if err != nil {
		return err
	}

	switch {
	case res.UpToDate:
		_, err = fmt.Fprintf(stdout, "quota-wake %s is already up to date.\n", res.CurrentVersion)
	case res.CheckOnly:
		_, err = fmt.Fprintf(stdout, "Update available: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.AssetName)
	case res.Updated:
		_, err = fmt.Fprintf(stdout, "Updated quota-wake %s -> %s (sha256 %s)\n", res.CurrentVersion, res.LatestVersion, res.SHA256)
	default:
		_, err = fmt.Fprintf(stdout, "Current: %s, Latest: %s\n", res.CurrentVersion, res.LatestVersion)
	}
	return err
}

func cmdHelpAgent(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("help-agent", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "override config.yaml path to display")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *cfgPath
	if path == "" {
		if resolved, err := config.DefaultConfigPath(); err == nil {
			path = resolved
		} else {
			path = "config.yaml"
		}
	}
	_, err := fmt.Fprintf(stdout, `quota-wake agent guide
config_path: %s
invariants:
  - warmup_only_at_100_percent: never invoke an LLM unless remaining_fraction >= 0.999 (agy) or used_percent == 0 (codex)
  - sequential_execution: targets run one at a time; single target failure does not abort remaining targets
  - secret_hygiene: never write OAuth tokens or auth.json secrets into config.yaml
schema:
  schedule.daily_at: "HH:MM" (24h local time, e.g. "09:00")
  schedule.interval: Go duration override (e.g. "6h", "12h")
  warmup.prompt: global minimal warmup prompt
  warmup.timeout: Go duration (default "45s")
  auto_update.enabled: true|false (default true)
  auto_update.repo: GitHub "owner/repo" (default "SpIvanM/quota-wake")
  auto_update.check_interval: Go duration (default "24h")
  targets[].enabled: true|false
  targets[].check_interval: per-target Go duration (e.g. "6h", "24h")
  targets[].model: optional agy model pin
  targets[].prompt: optional per-target prompt override
commands:
  inspect_targets: quota-wake scan --json
  check_status: quota-wake status --json
  dry_run_verify: quota-wake run --dry-run
  apply_schedule: quota-wake schedule sync
  preview_schedule: quota-wake schedule sync --dry-run
  check_update: quota-wake self-update --check
  install_update: quota-wake self-update
`, path)
	return err
}

func resolveConfigPath(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	return config.DefaultConfigPath()
}

func renderReport(w io.Writer, report runner.Report, asJSON bool) error {
	if asJSON {
		return runner.WriteJSON(w, report)
	}
	return runner.WriteTable(w, report)
}
