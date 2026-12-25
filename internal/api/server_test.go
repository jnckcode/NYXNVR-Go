/*
 * @file server_test.go
 * @description Anti-regression tests untuk ServeMux route registration, security headers, validasi URL stream (cegah FFmpeg scheme/flag injection), dan static path containment.
 * @functions TestNewServerNoRoutePanic, TestSecurityHeadersAndValidateStreamURL, TestStaticPathTraversalBlocked
 * @dependencies net/http, net/http/httptest, os, path/filepath, testing, internal/api, internal/config
 */

package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/config"
)

func TestNewServerNoRoutePanic(t *testing.T) {
	srv := NewServer(Deps{Config: config.DefaultConfig()})
	if srv == nil || srv.Handler == nil {
		t.Fatal("expected initialized HTTP server")
	}
}

func TestSecurityHeadersAndValidateStreamURL(t *testing.T) {
	srv := NewServer(Deps{Config: config.DefaultConfig()})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/health, got %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing X-Frame-Options: DENY")
	}

	valid := []string{
		"rtsp://192.168.1.7/live/ch00_0",
		"rtsps://cam.local:8554/stream1",
		"http://192.168.1.8:8080/video",
		"https://example.com/live.m3u8",
	}
	for _, u := range valid {
		if err := validateStreamURL(u); err != nil {
			t.Fatalf("expected valid URL %q, got error: %v", u, err)
		}
	}

	invalid := []string{
		"file:///etc/passwd",
		"concat:/etc/passwd",
		"-re",
		"ftp://192.168.1.1/file",
		"rtsp://",
	}
	for _, u := range invalid {
		if err := validateStreamURL(u); err == nil {
			t.Fatalf("expected error for unsafe URL %q", u)
		}
	}
}

func TestStaticPathTraversalBlocked(t *testing.T) {
	root := t.TempDir()
	staticDir := filepath.Join(root, "public")
	if err := os.MkdirAll(staticDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("OK_INDEX"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("TOP_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.StaticDir = staticDir
	srv := NewServer(Deps{Config: cfg})

	req := httptest.NewRequest(http.MethodGet, "/../secret.txt", nil)
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)

	if strings.Contains(rec.Body.String(), "TOP_SECRET") {
		t.Fatal("path traversal leaked file outside StaticDir!")
	}
}
