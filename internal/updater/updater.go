// Package updater checks GitHub Releases, verifies SHA-256 checksums, and
// atomically replaces the running quota-wake executable.
package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SpIvanM/quota-wake/internal/config"
)

const (
	defaultAPIBaseURL = "https://api.github.com"
	maxJSONBytes      = 1 << 20   // 1 MiB
	maxChecksumBytes  = 1 << 20   // 1 MiB
	maxArchiveBytes   = 100 << 20 // 100 MiB
	maxBinaryBytes    = 100 << 20 // 100 MiB
	checksumsAsset    = "checksums.txt"
)

// Release represents the relevant subset of a GitHub Release API response.
type Release struct {
	TagName string  `json:"tag_name"`
	HTMLURL string  `json:"html_url"`
	Assets  []Asset `json:"assets"`
}

// Asset represents a single downloadable artifact attached to a GitHub Release.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// Options configures a self-update check or installation.
type Options struct {
	Repo           string
	CurrentVersion string
	TargetVersion  string
	GOOS           string
	GOARCH         string
	ExecutablePath string
	APIBaseURL     string
	HTTPClient     *http.Client
	CheckOnly      bool
}

// Result describes the outcome of a Run call.
type Result struct {
	CurrentVersion string
	LatestVersion  string
	AssetName      string
	SHA256         string
	ExecutablePath string
	CheckOnly      bool
	UpToDate       bool
	Updated        bool
}

// AssetName returns the expected release archive name for the target OS and architecture.
func AssetName(goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("quota-wake_%s_%s%s", goos, goarch, ext)
}

// Run checks for a matching GitHub Release and optionally downloads, verifies, and installs it.
func Run(ctx context.Context, opts Options) (Result, error) {
	o, err := normalizeOptions(opts)
	if err != nil {
		return Result{}, err
	}

	release, err := fetchRelease(ctx, o)
	if err != nil {
		return Result{}, err
	}

	assetName := AssetName(o.GOOS, o.GOARCH)
	res := Result{
		CurrentVersion: o.CurrentVersion,
		LatestVersion:  release.TagName,
		AssetName:      assetName,
		ExecutablePath: o.ExecutablePath,
		CheckOnly:      o.CheckOnly,
	}

	if o.TargetVersion == "" && isUpToDate(o.CurrentVersion, release.TagName) {
		res.UpToDate = true
		return res, nil
	}
	if o.TargetVersion != "" && strings.EqualFold(normalizeVersion(o.CurrentVersion), normalizeVersion(release.TagName)) {
		res.UpToDate = true
		return res, nil
	}
	if o.CheckOnly {
		return res, nil
	}

	asset, ok := findAsset(release.Assets, assetName)
	if !ok {
		return res, fmt.Errorf("updater: release %s missing asset %s", release.TagName, assetName)
	}
	sumAsset, ok := findAsset(release.Assets, checksumsAsset)
	if !ok {
		return res, fmt.Errorf("updater: release %s missing %s", release.TagName, checksumsAsset)
	}

	checksumData, err := downloadBytes(ctx, o, sumAsset.BrowserDownloadURL, maxChecksumBytes)
	if err != nil {
		return res, fmt.Errorf("updater: download %s: %w", checksumsAsset, err)
	}
	expectedSum, err := lookupChecksum(string(checksumData), assetName)
	if err != nil {
		return res, err
	}

	archiveData, err := downloadBytes(ctx, o, asset.BrowserDownloadURL, maxArchiveBytes)
	if err != nil {
		return res, fmt.Errorf("updater: download %s: %w", assetName, err)
	}

	actualSumBytes := sha256.Sum256(archiveData)
	actualSum := hex.EncodeToString(actualSumBytes[:])
	if subtle.ConstantTimeCompare([]byte(actualSum), []byte(expectedSum)) != 1 {
		return res, fmt.Errorf("updater: checksum mismatch for %s (got %s, want %s)", assetName, actualSum, expectedSum)
	}

	binName := "quota-wake"
	if o.GOOS == "windows" {
		binName = "quota-wake.exe"
	}
	binData, err := extractBinary(archiveData, assetName, binName)
	if err != nil {
		return res, fmt.Errorf("updater: extract %s: %w", assetName, err)
	}

	if err := replaceBinaryAtomically(o.ExecutablePath, binData, o.GOOS); err != nil {
		return res, fmt.Errorf("updater: replace %s: %w", o.ExecutablePath, err)
	}

	res.SHA256 = actualSum
	res.Updated = true
	return res, nil
}

func normalizeOptions(opts Options) (Options, error) {
	if strings.TrimSpace(opts.Repo) == "" {
		opts.Repo = config.DefaultAutoUpdateRepo
	}
	owner, repo, ok := strings.Cut(strings.TrimSpace(opts.Repo), "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return opts, fmt.Errorf("updater: invalid repo %q (want owner/repo)", opts.Repo)
	}
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.GOARCH == "" {
		opts.GOARCH = runtime.GOARCH
	}
	if opts.APIBaseURL == "" {
		opts.APIBaseURL = defaultAPIBaseURL
	}
	opts.APIBaseURL = strings.TrimRight(opts.APIBaseURL, "/")
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if opts.ExecutablePath == "" {
		exe, err := os.Executable()
		if err != nil {
			return opts, fmt.Errorf("updater: resolve executable path: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		opts.ExecutablePath = exe
	}
	return opts, nil
}

func fetchRelease(ctx context.Context, o Options) (Release, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", o.APIBaseURL, o.Repo)
	if strings.TrimSpace(o.TargetVersion) != "" {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/tags/%s", o.APIBaseURL, o.Repo, strings.TrimSpace(o.TargetVersion))
	}
	data, err := downloadBytes(ctx, o, endpoint, maxJSONBytes)
	if err != nil {
		return Release{}, fmt.Errorf("updater: fetch release: %w", err)
	}
	var rel Release
	if err := json.Unmarshal(data, &rel); err != nil {
		return Release{}, fmt.Errorf("updater: parse release JSON: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return Release{}, errors.New("updater: release response missing tag_name")
	}
	return rel, nil
}

func downloadBytes(ctx context.Context, o Options, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	ua := "quota-wake"
	if o.CurrentVersion != "" {
		ua = "quota-wake/" + o.CurrentVersion
	}
	req.Header.Set("User-Agent", ua)

	resp, err := o.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response exceeds limit of %d bytes", maxBytes)
	}
	return data, nil
}

func findAsset(assets []Asset, name string) (Asset, bool) {
	for _, a := range assets {
		if a.Name == name {
			return a, true
		}
	}
	return Asset{}, false
}

func lookupChecksum(checksumsText, assetName string) (string, error) {
	for _, line := range strings.Split(checksumsText, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		file := strings.TrimPrefix(fields[1], "*")
		if file == assetName || filepath.Base(file) == assetName {
			if len(sum) != 64 {
				return "", fmt.Errorf("updater: invalid sha256 length for %s", assetName)
			}
			if _, err := hex.DecodeString(sum); err != nil {
				return "", fmt.Errorf("updater: invalid sha256 hex for %s: %w", assetName, err)
			}
			return sum, nil
		}
	}
	return "", fmt.Errorf("updater: checksum entry not found for %s", assetName)
}

func extractBinary(archiveData []byte, assetName, targetName string) ([]byte, error) {
	if strings.HasSuffix(assetName, ".zip") {
		return extractFromZip(archiveData, targetName)
	}
	return extractFromTarGz(archiveData, targetName)
}

func extractFromTarGz(data []byte, targetName string) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if !isSafeTargetEntry(hdr.Name, targetName) {
			continue
		}
		return readLimited(tr, maxBinaryBytes)
	}
	return nil, fmt.Errorf("binary %q not found in tar.gz archive", targetName)
}

func extractFromZip(data []byte, targetName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !isSafeTargetEntry(f.Name, targetName) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		out, readErr := readLimited(rc, maxBinaryBytes)
		_ = rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		return out, nil
	}
	return nil, fmt.Errorf("binary %q not found in zip archive", targetName)
}

func isSafeTargetEntry(entryName, targetName string) bool {
	cleaned := filepath.Clean(entryName)
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return false
	}
	return filepath.Base(cleaned) == targetName
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	out, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > limit {
		return nil, fmt.Errorf("binary exceeds limit of %d bytes", limit)
	}
	return out, nil
}

func replaceBinaryAtomically(execPath string, data []byte, goos string) error {
	dir := filepath.Dir(execPath)
	tmp, err := os.CreateTemp(dir, ".quota-wake-update-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if goos == "windows" {
		oldPath := execPath + ".old"
		_ = os.Remove(oldPath)
		if _, err := os.Stat(execPath); err == nil {
			if err := os.Rename(execPath, oldPath); err != nil {
				return fmt.Errorf("move current binary to .old: %w", err)
			}
			if err := os.Rename(tmpPath, execPath); err != nil {
				_ = os.Rename(oldPath, execPath)
				return fmt.Errorf("move new binary into place: %w", err)
			}
			cleanup = false
			return nil
		}
	}

	if err := os.Rename(tmpPath, execPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func isUpToDate(current, latest string) bool {
	c := normalizeVersion(current)
	l := normalizeVersion(latest)
	if c == "" || strings.EqualFold(c, "dev") {
		return false
	}
	if strings.EqualFold(c, l) {
		return true
	}
	cp, cok := parseSemver(c)
	lp, lok := parseSemver(l)
	if cok && lok {
		for i := 0; i < 3; i++ {
			if cp[i] != lp[i] {
				return cp[i] > lp[i]
			}
		}
		return true
	}
	return false
}

func parseSemver(raw string) ([3]int, bool) {
	var out [3]int
	core, _, _ := strings.Cut(raw, "-")
	parts := strings.Split(core, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
