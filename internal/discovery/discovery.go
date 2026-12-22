// Package discovery scans the local OS, other WSL/Linux users, and host bridges
// to produce a deduplicated list of quota-wake targets.
package discovery

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/SpIvanM/quota-wake/internal/config"
)

// FS abstracts filesystem inspection so discovery is testable without touching host files.
type FS interface {
	Exists(path string) bool
	IsExecutable(path string) bool
	IsDir(path string) bool
	ReadDir(path string) ([]string, error)
	ReadFile(path string) ([]byte, error)
}

// WSLUserProbe represents binaries found for a single user inside a WSL distro.
type WSLUserProbe struct {
	User     string
	Binaries []string
}

// Options configures a discovery scan. Zero fields fall back to OS defaults.
type Options struct {
	GOOS           string
	IsWSL          bool
	IsWSLSet       bool
	CurrentUser    string
	HomeDir        string
	FS             FS
	LookPath       func(string) (string, error)
	ListWSLDistros func(context.Context) ([]string, error)
	ProbeWSLUsers  func(ctx context.Context, distro string) ([]WSLUserProbe, error)
}

var skipWindowsUsers = map[string]struct{}{
	"all users":    {},
	"default":      {},
	"default user": {},
	"public":       {},
}

type osFS struct{}

func (osFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (osFS) IsExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func (osFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (osFS) ReadDir(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

func (osFS) ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// Scan discovers available agy and codex targets and returns a deduplicated slice.
func Scan(ctx context.Context, opts Options) ([]config.TargetConfig, error) {
	o := normalizeOptions(opts)

	var found []config.TargetConfig
	if o.GOOS == "windows" {
		found = append(found, scanWindowsLocal(o)...)
		found = append(found, scanWindowsWSLBridge(ctx, o)...)
	} else {
		found = append(found, scanUnixLocal(o)...)
		found = append(found, scanUnixOtherUsers(o)...)
		if o.IsWSL {
			found = append(found, scanWSLWindowsBridge(o)...)
		}
	}

	return Deduplicate(found), nil
}

func normalizeOptions(opts Options) Options {
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.FS == nil {
		opts.FS = osFS{}
	}
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	if opts.HomeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.HomeDir = h
		}
	}
	if opts.CurrentUser == "" {
		if u, err := user.Current(); err == nil {
			opts.CurrentUser = u.Username
		}
	}
	if !opts.IsWSLSet && opts.GOOS == "linux" && !opts.IsWSL {
		opts.IsWSL = detectWSL(opts.FS)
	}
	if opts.ListWSLDistros == nil && opts.GOOS == "windows" {
		opts.ListWSLDistros = defaultListWSLDistros
	}
	if opts.ProbeWSLUsers == nil && opts.GOOS == "windows" {
		opts.ProbeWSLUsers = defaultProbeWSLUsers
	}
	return opts
}

func detectWSL(fs FS) bool {
	if strings.TrimSpace(os.Getenv("WSL_DISTRO_NAME")) != "" {
		return true
	}
	raw, err := fs.ReadFile("/proc/version")
	if err != nil {
		return false
	}
	lower := strings.ToLower(string(raw))
	return strings.Contains(lower, "microsoft") || strings.Contains(lower, "wsl")
}

func agyCandidateNames() []string {
	names := make([]string, 0, 11)
	names = append(names, "agy")
	for i := 0; i <= 9; i++ {
		names = append(names, fmt.Sprintf("agy-%d", i))
	}
	return names
}

func scanUnixLocal(o Options) []config.TargetConfig {
	var out []config.TargetConfig
	seenAgyNames := map[string]string{} // name -> resolved binary
	seenProfileIdx := map[string]struct{}{}

	searchDirs := []string{
		filepath.Join(o.HomeDir, ".local", "bin"),
		"/usr/local/bin",
	}

	for _, name := range agyCandidateNames() {
		bin := findUnixBinary(o, name, searchDirs)
		if bin == "" {
			continue
		}
		seenAgyNames[name] = bin
		if idx, ok := strings.CutPrefix(name, "agy-"); ok {
			seenProfileIdx[idx] = struct{}{}
		}
		out = append(out, config.TargetConfig{
			ID:            name,
			Provider:      config.ProviderAgy,
			Env:           config.EnvLocal,
			Binary:        bin,
			CheckInterval: config.DefaultCheckInterval,
			Enabled:       true,
		})
	}

	// Check ~/.agy-profiles/{0..9} for profiles not already covered by agy-{0..9} wrapper.
	if baseAgy := seenAgyNames["agy"]; baseAgy != "" {
		profilesDir := filepath.Join(o.HomeDir, ".agy-profiles")
		if entries, err := o.FS.ReadDir(profilesDir); err == nil {
			for _, name := range entries {
				if len(name) != 1 || name[0] < '0' || name[0] > '9' {
					continue
				}
				if _, covered := seenProfileIdx[name]; covered {
					continue
				}
				profilePath := filepath.Join(profilesDir, name)
				if !o.FS.IsDir(profilePath) {
					continue
				}
				out = append(out, config.TargetConfig{
					ID:            fmt.Sprintf("agy-profile-%s", name),
					Provider:      config.ProviderAgy,
					Env:           config.EnvLocal,
					Binary:        baseAgy,
					Home:          profilePath,
					CheckInterval: config.DefaultCheckInterval,
					Enabled:       true,
				})
			}
		}
	}

	codexBin := findUnixBinary(o, "codex", searchDirs)
	if codexBin == "" {
		codexBin = findNVMBinary(o, o.HomeDir, "codex")
	}
	if codexBin != "" {
		out = append(out, config.TargetConfig{
			ID:            "codex",
			Provider:      config.ProviderCodex,
			Env:           config.EnvLocal,
			Binary:        codexBin,
			CheckInterval: config.DefaultCheckInterval,
			Enabled:       true,
		})
	}

	return out
}

func scanUnixOtherUsers(o Options) []config.TargetConfig {
	users, err := o.FS.ReadDir("/home")
	if err != nil {
		return nil
	}

	var out []config.TargetConfig
	for _, uname := range users {
		if uname == "" || uname == o.CurrentUser {
			continue
		}
		userHome := filepath.Join("/home", uname)
		binDir := filepath.Join(userHome, ".local", "bin")

		seenProfileIdx := map[string]struct{}{}
		var baseAgy string
		for _, name := range agyCandidateNames() {
			cand := filepath.Join(binDir, name)
			if !o.FS.IsExecutable(cand) {
				continue
			}
			if name == "agy" {
				baseAgy = cand
			}
			if idx, ok := strings.CutPrefix(name, "agy-"); ok {
				seenProfileIdx[idx] = struct{}{}
			}
			out = append(out, config.TargetConfig{
				ID:            fmt.Sprintf("%s-%s", name, sanitizeSlug(uname)),
				Provider:      config.ProviderAgy,
				Env:           config.EnvSudo,
				User:          uname,
				Binary:        cand,
				CheckInterval: config.DefaultCheckInterval,
				Enabled:       true,
			})
		}

		if baseAgy != "" {
			profilesDir := filepath.Join(userHome, ".agy-profiles")
			if entries, err := o.FS.ReadDir(profilesDir); err == nil {
				for _, idx := range entries {
					if len(idx) != 1 || idx[0] < '0' || idx[0] > '9' {
						continue
					}
					if _, covered := seenProfileIdx[idx]; covered {
						continue
					}
					profilePath := filepath.Join(profilesDir, idx)
					if !o.FS.IsDir(profilePath) {
						continue
					}
					out = append(out, config.TargetConfig{
						ID:            fmt.Sprintf("agy-profile-%s-%s", idx, sanitizeSlug(uname)),
						Provider:      config.ProviderAgy,
						Env:           config.EnvSudo,
						User:          uname,
						Binary:        baseAgy,
						Home:          profilePath,
						CheckInterval: config.DefaultCheckInterval,
						Enabled:       true,
					})
				}
			}
		}

		codexCand := filepath.Join(binDir, "codex")
		if !o.FS.IsExecutable(codexCand) {
			codexCand = findNVMBinary(o, userHome, "codex")
		}
		if codexCand != "" {
			out = append(out, config.TargetConfig{
				ID:            fmt.Sprintf("codex-%s", sanitizeSlug(uname)),
				Provider:      config.ProviderCodex,
				Env:           config.EnvSudo,
				User:          uname,
				Binary:        codexCand,
				CheckInterval: config.DefaultCheckInterval,
				Enabled:       true,
			})
		}
	}
	return out
}

func scanWSLWindowsBridge(o Options) []config.TargetConfig {
	winUsers, err := o.FS.ReadDir("/mnt/c/Users")
	if err != nil {
		return nil
	}

	var out []config.TargetConfig
	for _, uname := range winUsers {
		if _, skip := skipWindowsUsers[strings.ToLower(uname)]; skip {
			continue
		}
		userRoot := filepath.Join("/mnt/c/Users", uname)
		slug := sanitizeSlug(uname)

		codexCandidates := []string{
			filepath.Join(userRoot, "AppData", "Roaming", "npm", "codex.cmd"),
			filepath.Join(userRoot, ".local", "bin", "codex.cmd"),
		}
		for _, cand := range codexCandidates {
			if o.FS.Exists(cand) {
				out = append(out, config.TargetConfig{
					ID:            fmt.Sprintf("codex-win-%s", slug),
					Provider:      config.ProviderCodex,
					Env:           config.EnvWindows,
					Binary:        cand,
					Home:          userRoot,
					CheckInterval: config.DefaultCheckInterval,
					Enabled:       true,
				})
				break
			}
		}

		agyCandidates := []string{
			filepath.Join(userRoot, ".local", "bin", "agy.cmd"),
			filepath.Join(userRoot, ".local", "bin", "agy.exe"),
			filepath.Join(userRoot, "AppData", "Roaming", "npm", "agy.cmd"),
		}
		for _, cand := range agyCandidates {
			if o.FS.Exists(cand) {
				out = append(out, config.TargetConfig{
					ID:            fmt.Sprintf("agy-win-%s", slug),
					Provider:      config.ProviderAgy,
					Env:           config.EnvWindows,
					Binary:        cand,
					Home:          userRoot,
					CheckInterval: config.DefaultCheckInterval,
					Enabled:       true,
				})
				break
			}
		}
	}
	return out
}

func scanWindowsLocal(o Options) []config.TargetConfig {
	var out []config.TargetConfig
	for _, base := range []string{"agy.cmd", "agy.exe", "agy"} {
		if p, err := o.LookPath(base); err == nil && p != "" {
			out = append(out, config.TargetConfig{
				ID:            "agy-win",
				Provider:      config.ProviderAgy,
				Env:           config.EnvLocal,
				Binary:        p,
				CheckInterval: config.DefaultCheckInterval,
				Enabled:       true,
			})
			break
		}
	}
	for _, base := range []string{"codex.cmd", "codex.exe", "codex"} {
		if p, err := o.LookPath(base); err == nil && p != "" {
			out = append(out, config.TargetConfig{
				ID:            "codex-win",
				Provider:      config.ProviderCodex,
				Env:           config.EnvLocal,
				Binary:        p,
				CheckInterval: config.DefaultCheckInterval,
				Enabled:       true,
			})
			break
		}
	}
	return out
}

func scanWindowsWSLBridge(ctx context.Context, o Options) []config.TargetConfig {
	if o.ListWSLDistros == nil || o.ProbeWSLUsers == nil {
		return nil
	}
	distros, err := o.ListWSLDistros(ctx)
	if err != nil {
		return nil
	}

	var out []config.TargetConfig
	for _, distro := range distros {
		distro = strings.TrimSpace(distro)
		if distro == "" {
			continue
		}
		probes, err := o.ProbeWSLUsers(ctx, distro)
		if err != nil {
			continue
		}
		dSlug := sanitizeSlug(distro)
		for _, p := range probes {
			uSlug := sanitizeSlug(p.User)
			for _, bin := range p.Binaries {
				base := filepath.Base(bin)
				provider := config.ProviderAgy
				if strings.HasPrefix(base, "codex") {
					provider = config.ProviderCodex
				}
				out = append(out, config.TargetConfig{
					ID:            fmt.Sprintf("%s-wsl-%s-%s", sanitizeSlug(base), dSlug, uSlug),
					Provider:      provider,
					Env:           config.EnvWSL,
					Distro:        distro,
					User:          p.User,
					Binary:        bin,
					CheckInterval: config.DefaultCheckInterval,
					Enabled:       true,
				})
			}
		}
	}
	return out
}

func findUnixBinary(o Options, name string, searchDirs []string) string {
	for _, dir := range searchDirs {
		cand := filepath.Join(dir, name)
		if o.FS.IsExecutable(cand) {
			return cand
		}
	}
	if p, err := o.LookPath(name); err == nil && p != "" {
		// On WSL, skip /mnt/<drive>/ interop shims; Windows targets are emitted with env=windows.
		if o.IsWSL && isWSLMountPath(p) {
			return ""
		}
		return p
	}
	return ""
}

func findNVMBinary(o Options, homeDir, name string) string {
	if homeDir == "" {
		return ""
	}
	nodeRoot := filepath.Join(homeDir, ".nvm", "versions", "node")
	versions, err := o.FS.ReadDir(nodeRoot)
	if err != nil || len(versions) == 0 {
		return ""
	}
	sorted := make([]string, len(versions))
	copy(sorted, versions)
	sort.Slice(sorted, func(i, j int) bool {
		return compareVersionDesc(sorted[i], sorted[j])
	})
	for _, ver := range sorted {
		cand := filepath.Join(nodeRoot, ver, "bin", name)
		if o.FS.IsExecutable(cand) {
			return cand
		}
	}
	return ""
}

func compareVersionDesc(a, b string) bool {
	pa := parseVersionParts(a)
	pb := parseVersionParts(b)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	if len(pa) != len(pb) {
		return len(pa) > len(pb)
	}
	return a > b
}

func parseVersionParts(raw string) []int {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	fields := strings.Split(s, ".")
	parts := make([]int, 0, len(fields))
	for _, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			break
		}
		parts = append(parts, n)
	}
	return parts
}

func isWSLMountPath(path string) bool {
	return len(path) >= 7 && strings.HasPrefix(path, "/mnt/") && path[5] >= 'a' && path[5] <= 'z' && path[6] == '/'
}

// Deduplicate removes targets pointing to the same canonical provider/env/distro/user/binary/home
// and ensures unique sanitized IDs.
func Deduplicate(targets []config.TargetConfig) []config.TargetConfig {
	seenKeys := make(map[string]struct{}, len(targets))
	seenIDs := make(map[string]int, len(targets))
	out := make([]config.TargetConfig, 0, len(targets))

	for _, t := range targets {
		env := t.Env
		if env == "" {
			env = config.EnvLocal
		}
		t.Env = env
		key := strings.Join([]string{
			t.Provider,
			env,
			strings.ToLower(t.Distro),
			strings.ToLower(t.User),
			t.Binary,
			t.Home,
		}, "|")
		if _, dup := seenKeys[key]; dup {
			continue
		}
		seenKeys[key] = struct{}{}

		baseID := sanitizeSlug(t.ID)
		if baseID == "" {
			baseID = t.Provider
		}
		if count, exists := seenIDs[baseID]; exists {
			seenIDs[baseID] = count + 1
			t.ID = fmt.Sprintf("%s-%d", baseID, count+1)
		} else {
			seenIDs[baseID] = 1
			t.ID = baseID
		}
		out = append(out, t)
	}
	return out
}

func sanitizeSlug(raw string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

func defaultListWSLDistros(ctx context.Context) ([]string, error) {
	cmd := exec.CommandContext(ctx, "wsl.exe", "-l", "-q")
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	// wsl.exe often emits UTF-16LE with NUL bytes.
	cleaned := bytes.ReplaceAll(raw, []byte{0}, nil)
	lines := strings.Split(strings.ReplaceAll(string(cleaned), "\r\n", "\n"), "\n")
	var distros []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			distros = append(distros, line)
		}
	}
	return distros, nil
}

func defaultProbeWSLUsers(ctx context.Context, distro string) ([]WSLUserProbe, error) {
	script := `for d in /home/*; do [ -d "$d" ] || continue; u=$(basename "$d"); for b in "$d/.local/bin/agy" "$d/.local/bin/agy-"[0-9] "$d/.local/bin/codex" "$d"/.nvm/versions/node/*/bin/codex; do [ -x "$b" ] && echo "$u|$b"; done; done`
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distro, "--", "sh", "-c", script)
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	byUser := map[string][]string{}
	var order []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		u, b, ok := strings.Cut(line, "|")
		if !ok || u == "" || b == "" {
			continue
		}
		if _, exists := byUser[u]; !exists {
			order = append(order, u)
		}
		byUser[u] = append(byUser[u], b)
	}
	probes := make([]WSLUserProbe, 0, len(order))
	for _, u := range order {
		probes = append(probes, WSLUserProbe{User: u, Binaries: byUser[u]})
	}
	return probes, nil
}
