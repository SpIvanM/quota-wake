package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func buildZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newMockReleaseServer(t *testing.T, tag, assetName string, assetData []byte, checksums string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/SpIvanM/quota-wake/releases/latest", "/repos/SpIvanM/quota-wake/releases/tags/" + tag:
			rel := Release{
				TagName: tag,
				Assets: []Asset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName, Size: int64(len(assetData))},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/download/checksums.txt", Size: int64(len(checksums))},
				},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(rel)
		case "/download/" + assetName:
			_, _ = w.Write(assetData)
		case "/download/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestUpdaterCheckOnlyAndUpToDate(t *testing.T) {
	asset := buildTarGz(t, "quota-wake", []byte("new-bin"))
	checksums := fmt.Sprintf("%s  quota-wake_linux_amd64.tar.gz\n", sha256Hex(asset))
	srv := newMockReleaseServer(t, "v0.2.0", "quota-wake_linux_amd64.tar.gz", asset, checksums)

	execPath := filepath.Join(t.TempDir(), "quota-wake")
	if err := os.WriteFile(execPath, []byte("old-bin"), 0o600); err != nil {
		t.Fatalf("write old bin: %v", err)
	}

	// Check-only sees update without modifying executable.
	res, err := Run(context.Background(), Options{
		Repo:           "SpIvanM/quota-wake",
		CurrentVersion: "v0.1.0",
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: execPath,
		APIBaseURL:     srv.URL,
		CheckOnly:      true,
	})
	if err != nil {
		t.Fatalf("check-only Run: %v", err)
	}
	if res.UpToDate || res.Updated || !res.CheckOnly || res.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected check-only result: %+v", res)
	}
	got, _ := os.ReadFile(execPath)
	if string(got) != "old-bin" {
		t.Fatalf("check-only modified executable: %q", string(got))
	}

	// Same or newer version reports up-to-date.
	res, err = Run(context.Background(), Options{
		Repo:           "SpIvanM/quota-wake",
		CurrentVersion: "v0.2.0",
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: execPath,
		APIBaseURL:     srv.URL,
	})
	if err != nil {
		t.Fatalf("up-to-date Run: %v", err)
	}
	if !res.UpToDate || res.Updated {
		t.Fatalf("expected up-to-date, got %+v", res)
	}
}

func TestUpdaterRejectsBadChecksum(t *testing.T) {
	asset := buildTarGz(t, "quota-wake", []byte("tampered"))
	badSum := strings.Repeat("0", 64)
	checksums := fmt.Sprintf("%s  quota-wake_linux_amd64.tar.gz\n", badSum)
	srv := newMockReleaseServer(t, "v0.2.0", "quota-wake_linux_amd64.tar.gz", asset, checksums)

	execPath := filepath.Join(t.TempDir(), "quota-wake")
	if err := os.WriteFile(execPath, []byte("original"), 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	_, err := Run(context.Background(), Options{
		Repo:           "SpIvanM/quota-wake",
		CurrentVersion: "v0.1.0",
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: execPath,
		APIBaseURL:     srv.URL,
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "checksum") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	got, _ := os.ReadFile(execPath)
	if string(got) != "original" {
		t.Fatalf("bad checksum must not replace executable, got %q", string(got))
	}
}

func TestUpdaterDownloadsVerifiesAndReplacesTarGzAndZip(t *testing.T) {
	t.Run("linux tar.gz", func(t *testing.T) {
		newBin := []byte("#!/bin/sh\necho v0.2.0\n")
		asset := buildTarGz(t, "quota-wake", newBin)
		sum := sha256Hex(asset)
		checksums := fmt.Sprintf("%s  quota-wake_linux_amd64.tar.gz\n", sum)
		srv := newMockReleaseServer(t, "v0.2.0", "quota-wake_linux_amd64.tar.gz", asset, checksums)

		execPath := filepath.Join(t.TempDir(), "quota-wake")
		if err := os.WriteFile(execPath, []byte("old"), 0o600); err != nil {
			t.Fatalf("write old: %v", err)
		}

		res, err := Run(context.Background(), Options{
			Repo:           "SpIvanM/quota-wake",
			CurrentVersion: "v0.1.0",
			TargetVersion:  "v0.2.0",
			GOOS:           "linux",
			GOARCH:         "amd64",
			ExecutablePath: execPath,
			APIBaseURL:     srv.URL,
		})
		if err != nil {
			t.Fatalf("Run tar.gz: %v", err)
		}
		if !res.Updated || res.SHA256 != sum {
			t.Fatalf("unexpected result: %+v", res)
		}
		got, err := os.ReadFile(execPath)
		if err != nil || !bytes.Equal(got, newBin) {
			t.Fatalf("replaced binary mismatch: err=%v got=%q", err, string(got))
		}
	})

	t.Run("windows zip", func(t *testing.T) {
		newBin := []byte("MZ-new-windows-binary")
		asset := buildZip(t, "quota-wake.exe", newBin)
		sum := sha256Hex(asset)
		checksums := fmt.Sprintf("%s  quota-wake_windows_amd64.zip\n", sum)
		srv := newMockReleaseServer(t, "v0.3.0", "quota-wake_windows_amd64.zip", asset, checksums)

		execPath := filepath.Join(t.TempDir(), "quota-wake.exe")
		if err := os.WriteFile(execPath, []byte("old-exe"), 0o600); err != nil {
			t.Fatalf("write old exe: %v", err)
		}

		res, err := Run(context.Background(), Options{
			Repo:           "SpIvanM/quota-wake",
			CurrentVersion: "v0.2.0",
			GOOS:           "windows",
			GOARCH:         "amd64",
			ExecutablePath: execPath,
			APIBaseURL:     srv.URL,
		})
		if err != nil {
			t.Fatalf("Run zip: %v", err)
		}
		if !res.Updated || res.SHA256 != sum {
			t.Fatalf("unexpected result: %+v", res)
		}
		got, err := os.ReadFile(execPath)
		if err != nil || !bytes.Equal(got, newBin) {
			t.Fatalf("replaced exe mismatch: err=%v got=%q", err, string(got))
		}
	})
}
