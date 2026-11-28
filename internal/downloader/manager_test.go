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

func TestSelectFormatURLs(t *testing.T) {
	formats := []ytDlpFormat{
		{FormatID: "18", Ext: "mp4", URL: "https://cdn/prog360.mp4", VCodec: "avc1", ACodec: "mp4a", Height: 360, TBR: 500, HTTPHeaders: map[string]string{"User-Agent": "TestUA/1.0"}},
		{FormatID: "137", Ext: "mp4", URL: "https://cdn/v1080.mp4", VCodec: "avc1", ACodec: "none", Height: 1080, TBR: 2500, Filesize: 20_000_000},
		{FormatID: "401", Ext: "mp4", URL: "https://cdn/v2160.mp4", VCodec: "av01", ACodec: "none", Height: 2160, TBR: 8000, Filesize: 60_000_000},
		{FormatID: "140", Ext: "m4a", URL: "https://cdn/a128.m4a", VCodec: "none", ACodec: "mp4a", TBR: 128, Filesize: 2_000_000},
	}

	best, _ := selectFormatURLs(formats, "video", "best")
	if len(best) != 2 || best[0] != "https://cdn/v2160.mp4" || best[1] != "https://cdn/a128.m4a" {
		t.Fatalf("unexpected best urls: %v", best)
	}

	hd, _ := selectFormatURLs(formats, "video", "1080")
	if len(hd) != 2 || hd[0] != "https://cdn/v1080.mp4" || hd[1] != "https://cdn/a128.m4a" {
		t.Fatalf("unexpected 1080p urls: %v", hd)
	}

	sd, ua := selectFormatURLs(formats, "video", "360")
	if len(sd) != 1 || sd[0] != "https://cdn/prog360.mp4" || ua != "TestUA/1.0" {
		t.Fatalf("expected progressive 360p url with UA, got %v %q", sd, ua)
	}

	aud, _ := selectFormatURLs(formats, "audio", "mp3-320")
	if len(aud) != 1 || aud[0] != "https://cdn/a128.m4a" {
		t.Fatalf("unexpected audio url: %v", aud)
	}

	vOpts := buildVideoFormats(formats, 120)
	if len(vOpts) < 2 || vOpts[0].Filesize != 62_000_000 {
		t.Fatalf("expected best filesize 62000000, got %+v", vOpts[0])
	}
	aOpts := buildAudioFormats(120, formats)
	if len(aOpts) != 3 || aOpts[0].Filesize == 0 {
		t.Fatalf("expected estimated audio sizes, got %+v", aOpts)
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
