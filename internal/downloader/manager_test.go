package downloader

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theboynewbie/serba-downloader/internal/config"
)

func TestParseProgressLine(t *testing.T) {
	line := "SERBA_PROG| 42.5%| 3.21MiB/s|00:12|downloading"
	upd, ok := ParseProgressLine(line)
	if !ok {
		t.Fatal("expected progress line to parse")
	}
	if upd.Percent != 42.5 {
		t.Fatalf("expected 42.5, got %v", upd.Percent)
	}
	if upd.Speed != "3.21MiB/s" {
		t.Fatalf("expected 3.21MiB/s, got %q", upd.Speed)
	}
	if upd.ETA != "00:12" {
		t.Fatalf("expected 00:12, got %q", upd.ETA)
	}

	if _, ok := ParseProgressLine("random log line"); ok {
		t.Fatal("expected non-progress line to return false")
	}

	fin, ok := ParseProgressLine("SERBA_PROG|100.0%|NA|00:00|finished")
	if !ok || fin.Status != "finished" || fin.Percent != 98 {
		t.Fatalf("unexpected finished progress parse: %+v, ok=%v", fin, ok)
	}
}

func TestEngineInspectCache(t *testing.T) {
	eng := NewEngine(config.Config{})
	sample := &MediaInfo{ID: "abc", Title: "Cached Title"}
	eng.setCachedInspect("https://youtu.be/abc", sample)

	got := eng.getCachedInspect("https://youtu.be/abc")
	if got == nil || got.Title != "Cached Title" {
		t.Fatalf("expected cached MediaInfo, got %+v", got)
	}
}

func TestBuildDownloadFilename(t *testing.T) {
	ascii, utf8 := BuildDownloadFilename(`GME - Sudah: (Official Lyric Video) / 4K?`, ".mp4")
	if utf8 != "GME - Sudah (Official Lyric Video) 4K.mp4" {
		t.Fatalf("unexpected utf8 filename: %q", utf8)
	}
	if ascii != utf8 {
		t.Fatalf("unexpected ascii filename: %q", ascii)
	}

	ascii2, utf82 := BuildDownloadFilename("日本語タイトル", ".mp3")
	if utf82 != "日本語タイトル.mp3" {
		t.Fatalf("unexpected non-ascii filename: %q", utf82)
	}
	if ascii2 != "serba-download.mp3" {
		t.Fatalf("expected fallback ascii name, got %q", ascii2)
	}
}

func TestExtractFinalFilePath(t *testing.T) {
	line := "SERBA_FILE:/data/downloads/abc/My Video.mp4"
	fp, ok := ExtractFinalFilePath(line)
	if !ok {
		t.Fatal("expected filepath to extract")
	}
	if fp != "/data/downloads/abc/My Video.mp4" {
		t.Fatalf("unexpected path %q", fp)
	}
}

func TestBuildFormatArgs(t *testing.T) {
	videoArgs := BuildFormatArgs("video", "1080")
	if len(videoArgs) < 4 || videoArgs[0] != "-f" {
		t.Fatalf("unexpected video args: %v", videoArgs)
	}

	audioArgs := BuildFormatArgs("audio", "mp3-320")
	if len(audioArgs) < 5 || audioArgs[0] != "-x" || audioArgs[2] != "mp3" {
		t.Fatalf("unexpected audio args: %v", audioArgs)
	}
}

type mockRunner struct{}

func (mockRunner) Download(_ context.Context, _ *Job, targetDir string, onProgress func(ProgressUpdate)) (string, int64, error) {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", 0, err
	}
	onProgress(ProgressUpdate{Percent: 50, Speed: "2MiB/s", ETA: "00:02", Status: "downloading", Stage: "Mengunduh..."})
	out := filepath.Join(targetDir, "sample.mp4")
	if err := os.WriteFile(out, []byte("hello"), 0o644); err != nil {
		return "", 0, err
	}
	return out, 5, nil
}

func TestManagerLifecycleAndSubscribe(t *testing.T) {
	cfg := config.Config{
		DownloadDir:   t.TempDir(),
		FileTTL:       time.Minute,
		MaxConcurrent: 2,
	}
	mgr := NewManager(cfg, mockRunner{})

	job, err := mgr.CreateJob(DownloadRequest{
		URL:     "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Mode:    "video",
		Quality: "720",
		Title:   "Test Video",
	})
	if err != nil {
		t.Fatalf("CreateJob failed: %v", err)
	}

	ch, cancel := mgr.Subscribe(job.ID)
	defer cancel()

	var completed bool
	deadline := time.After(3 * time.Second)
	for !completed {
		select {
		case snap := <-ch:
			if snap.Status == StatusCompleted {
				completed = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for job completion")
		}
	}

	jobs := mgr.ListJobs()
	if len(jobs) != 1 || jobs[0].Filename != "sample.mp4" {
		t.Fatalf("unexpected jobs list: %+v", jobs)
	}

	if err := mgr.DeleteJob(job.ID); err != nil {
		t.Fatalf("DeleteJob failed: %v", err)
	}
	if len(mgr.ListJobs()) != 0 {
		t.Fatal("expected jobs list to be empty after delete")
	}
}
