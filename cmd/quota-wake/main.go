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
)

var version = "dev"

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
	case "scan":
		return cmdScan(ctx, args[1:], stdout, stderr)
	case "init":
		return cmdInit(ctx, args[1:], stdout, stderr)
	case "status":
		return cmdStatus(ctx, args[1:], stdout, stderr)
	case "run":
		return cmdRun(ctx, args[1:], stdout, stderr)
	case "version", "--version", "-v":
		_, err := fmt.Fprintf(stdout, "quota-wake %s\n", version)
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
  scan      Discover local, sudo, WSL, and Windows CLI targets
  init      Scan environment and generate config.yaml with agent instructions
  status    Show live quota status without triggering warmups
  run       Check quotas sequentially and warm up targets strictly at 100%
  version   Print version information`)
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
