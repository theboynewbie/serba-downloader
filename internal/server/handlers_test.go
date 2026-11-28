package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func (fakeInspector) FetchFormats(_ context.Context, _ string) (*downloader.FormatsResponse, error) {
	return &downloader.FormatsResponse{
		Duration:     65,
		DurationText: "1:05",
		VideoFormats: []downloader.FormatOption{{ID: "best", Label: "Kualitas Terbaik", Quality: "best", Container: "MP4", Filesize: 1234567, Mode: "video"}},
		AudioFormats: []downloader.FormatOption{{ID: "mp3-320", Label: "MP3 320 kbps", Quality: "mp3-320", Container: "MP3", Filesize: 2600000, Mode: "audio"}},
	}, nil
}

func (fakeInspector) StreamDownload(_ context.Context, _ string, mode, _ string) (*downloader.StreamResult, error) {
	if mode == "audio" {
		return &downloader.StreamResult{
			Body:        io.NopCloser(strings.NewReader("mp3-bytes")),
			ContentType: "audio/mpeg",
			Ext:         ".mp3",
		}, nil
	}
	return &downloader.StreamResult{
		Body:          io.NopCloser(strings.NewReader("mp4-bytes")),
		ContentType:   "video/mp4",
		Ext:           ".mp4",
		ContentLength: 9,
	}, nil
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
		Port:          "7000",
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

func TestStreamDownloadEndpoint(t *testing.T) {
	srv := newTestServer(t)

	// Invalid URL should fail with 400
	badReq := httptest.NewRequest(http.MethodGet, "/api/stream?url=https://example.com/v", nil)
	badRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid url, got %d", badRec.Code)
	}

	// Valid URL streams directly with video title in Content-Disposition (including path filename & RFC 5987)
	req := httptest.NewRequest(http.MethodGet, "/api/stream/GME%20-%20Sudah%20(Official%20Lyric%20Video).mp4?url=https://www.youtube.com/watch?v=B0dHBemiP4E&mode=video&quality=720&title=GME+-+Sudah+(Official+Lyric+Video)", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	disp := rec.Header().Get("Content-Disposition")
	if !strings.Contains(disp, `filename="GME - Sudah (Official Lyric Video).mp4"`) {
		t.Fatalf("expected video title in Content-Disposition, got %q", disp)
	}
	if !strings.Contains(disp, `filename*=UTF-8''GME%20-%20Sudah%20%28Official%20Lyric%20Video%29.mp4`) {
		t.Fatalf("expected RFC 5987 encoded parentheses in Content-Disposition, got %q", disp)
	}
	if rec.Body.String() != "mp4-bytes" {
		t.Fatalf("unexpected stream body: %q", rec.Body.String())
	}
}
