package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theboynewbie/serba-downloader/internal/config"
	"github.com/theboynewbie/serba-downloader/internal/downloader"
	"github.com/theboynewbie/serba-downloader/internal/platform"
)

type fakeInspector struct{}

func (fakeInspector) Inspect(_ context.Context, rawURL string) (*downloader.MediaInfo, error) {
	plat, norm, err := platform.Detect(rawURL)
	if err != nil {
		return nil, err
	}
	return &downloader.MediaInfo{
		ID:           "test123",
		Title:        "Sample Video",
		Uploader:     "Creator",
		Duration:     65,
		DurationText: "1:05",
		Platform:     plat,
		WebpageURL:   norm,
	}, nil
}

func (fakeInspector) CheckHealth(_ context.Context) (string, bool, error) {
	return "2026.01.01", true, nil
}

type fakeRunner struct{}

func (fakeRunner) Download(_ context.Context, _ *downloader.Job, targetDir string, _ func(downloader.ProgressUpdate)) (string, int64, error) {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", 0, err
	}
	p := filepath.Join(targetDir, "sample.mp4")
	if err := os.WriteFile(p, []byte("video"), 0o644); err != nil {
		return "", 0, err
	}
	return p, 5, nil
}

func newTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.Config{
		Port:          "8080",
		DownloadDir:   t.TempDir(),
		FileTTL:       10 * time.Minute,
		MaxConcurrent: 2,
	}
	mgr := downloader.NewManager(cfg, fakeRunner{})
	return New(cfg, fakeInspector{}, mgr)
}

func TestHealthEndpoint(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()

	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "ok" || body["app"] != "Serba Download" {
		t.Fatalf("unexpected health payload: %+v", body)
	}
}

func TestInfoValidation(t *testing.T) {
	srv := newTestServer(t)

	// Invalid platform
	req := httptest.NewRequest(http.MethodPost, "/api/info", bytes.NewBufferString(`{"url":"https://example.com/v"}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported url, got %d", rec.Code)
	}

	// Valid YouTube URL
	req2 := httptest.NewRequest(http.MethodPost, "/api/info", bytes.NewBufferString(`{"url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ"}`))
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid youtube url, got %d", rec2.Code)
	}
}

func TestThumbnailProxySSRFProtection(t *testing.T) {
	srv := newTestServer(t)

	cases := []string{
		"/api/thumbnail",
		"/api/thumbnail?url=http://example.com/a.jpg",
		"/api/thumbnail?url=https://127.0.0.1/a.jpg",
		"/api/thumbnail?url=https://localhost/a.jpg",
		"/api/thumbnail?url=https://192.168.1.1/a.jpg",
	}

	for _, target := range cases {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusForbidden {
			t.Fatalf("expected 400 or 403 for %q, got %d", target, rec.Code)
		}
	}
}
