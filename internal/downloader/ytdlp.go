package downloader

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/theboynewbie/serba-downloader/internal/config"
	"github.com/theboynewbie/serba-downloader/internal/platform"
)

const (
	progressPrefix = "SERBA_PROG|"
	filePrefix     = "SERBA_FILE:"
	inspectTTL     = 5 * time.Minute
)

type cachedInspect struct {
	info      *MediaInfo
	expiresAt time.Time
}

// Engine wraps yt-dlp and ffmpeg execution.
type Engine struct {
	cfg        config.Config
	httpClient *http.Client
	cacheMu    sync.RWMutex
	cache      map[string]cachedInspect
}

// NewEngine creates a downloader Engine using the given configuration.
func NewEngine(cfg config.Config) *Engine {
	return &Engine{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		cache: make(map[string]cachedInspect),
	}
}

// CheckHealth verifies that yt-dlp and ffmpeg binaries are reachable.
func (e *Engine) CheckHealth(ctx context.Context) (ytDlpVersion string, ffmpegOK bool, err error) {
	out, err := exec.CommandContext(ctx, e.cfg.YtDlpPath, "--version").Output()
	if err != nil {
		return "", false, fmt.Errorf("yt-dlp unavailable: %w", err)
	}
	ytDlpVersion = strings.TrimSpace(string(out))

	if err := exec.CommandContext(ctx, e.cfg.FFmpegPath, "-version").Run(); err == nil {
		ffmpegOK = true
	}
	return ytDlpVersion, ffmpegOK, nil
}

type ytDlpDump struct {
	ID         string        `json:"id"`
	Title      string        `json:"title"`
	Uploader   string        `json:"uploader"`
	Channel    string        `json:"channel"`
	Duration   float64       `json:"duration"`
	Thumbnail  string        `json:"thumbnail"`
	WebpageURL string        `json:"webpage_url"`
	Formats    []ytDlpFormat `json:"formats"`
}

type ytDlpFormat struct {
	FormatID       string  `json:"format_id"`
	Ext            string  `json:"ext"`
	VCodec         string  `json:"vcodec"`
	ACodec         string  `json:"acodec"`
	Height         int     `json:"height"`
	Width          int     `json:"width"`
	Filesize       int64   `json:"filesize"`
	FilesizeApprox int64   `json:"filesize_approx"`
	TBR            float64 `json:"tbr"`
}

// Inspect fetches media metadata and available formats without downloading.
func (e *Engine) Inspect(ctx context.Context, rawURL string) (*MediaInfo, error) {
	plat, normalizedURL, err := platform.Detect(rawURL)
	if err != nil {
		return nil, err
	}

	if cached := e.getCachedInspect(normalizedURL); cached != nil {
		return cached, nil
	}

	if fastInfo, ok := e.inspectFast(ctx, plat, normalizedURL); ok {
		e.setCachedInspect(normalizedURL, fastInfo)
		return fastInfo, nil
	}

	inspectCtx, cancel := context.WithTimeout(ctx, e.cfg.MaxInspectTimeout)
	defer cancel()

	args := []string{
		"--dump-single-json",
		"--no-playlist",
		"--no-warnings",
		"--skip-download",
		"--force-ipv4",
		"--socket-timeout", "15",
		"--extractor-retries", "2",
	}
	args = e.appendCookieArgs(args)
	args = append(args, "--", normalizedURL)

	cmd := exec.CommandContext(inspectCtx, e.cfg.YtDlpPath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := friendlyYtDlpError(stderr.String(), err)
		return nil, errors.New(msg)
	}

	var dump ytDlpDump
	if err := json.Unmarshal(stdout.Bytes(), &dump); err != nil {
		return nil, fmt.Errorf("gagal membaca metadata media: %w", err)
	}

	uploader := strings.TrimSpace(dump.Uploader)
	if uploader == "" {
		uploader = strings.TrimSpace(dump.Channel)
	}
	title := strings.TrimSpace(dump.Title)
	if title == "" {
		title = fmt.Sprintf("%s media", plat)
	}
	dur := int64(dump.Duration)

	info := &MediaInfo{
		ID:           dump.ID,
		Title:        title,
		Uploader:     uploader,
		Duration:     dur,
		DurationText: formatDuration(dur),
		Thumbnail:    dump.Thumbnail,
		Platform:     plat,
		WebpageURL:   firstNonEmpty(dump.WebpageURL, normalizedURL),
		VideoFormats: buildVideoFormats(dump.Formats),
		AudioFormats: defaultAudioFormats(),
	}
	e.setCachedInspect(normalizedURL, info)
	return info, nil
}

func (e *Engine) getCachedInspect(key string) *MediaInfo {
	if e.cache == nil {
		return nil
	}
	e.cacheMu.RLock()
	entry, ok := e.cache[key]
	e.cacheMu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil
	}
	return entry.info
}

func (e *Engine) setCachedInspect(key string, info *MediaInfo) {
	if e.cache == nil || info == nil {
		return
	}
	e.cacheMu.Lock()
	e.cache[key] = cachedInspect{
		info:      info,
		expiresAt: time.Now().Add(inspectTTL),
	}
	e.cacheMu.Unlock()
}

type oEmbedResponse struct {
	Title        string `json:"title"`
	AuthorName   string `json:"author_name"`
	ThumbnailURL string `json:"thumbnail_url"`
}

func (e *Engine) inspectFast(ctx context.Context, plat platform.Platform, normalizedURL string) (*MediaInfo, bool) {
	if e.httpClient == nil {
		return nil, false
	}

	switch plat {
	case platform.YouTube:
		vid := platform.ExtractYouTubeID(normalizedURL)
		if vid == "" {
			return nil, false
		}
		watchURL := "https://www.youtube.com/watch?v=" + url.QueryEscape(vid)
		endpoint := "https://www.youtube.com/oembed?url=" + url.QueryEscape(watchURL) + "&format=json"
		oe, ok := e.fetchOEmbed(ctx, endpoint)
		if !ok || strings.TrimSpace(oe.Title) == "" {
			return nil, false
		}
		thumb := firstNonEmpty(oe.ThumbnailURL, fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", vid))
		return &MediaInfo{
			ID:           vid,
			Title:        strings.TrimSpace(oe.Title),
			Uploader:     strings.TrimSpace(oe.AuthorName),
			Thumbnail:    thumb,
			Platform:     platform.YouTube,
			WebpageURL:   watchURL,
			VideoFormats: defaultYouTubeVideoFormats(),
			AudioFormats: defaultAudioFormats(),
		}, true

	case platform.TikTok:
		endpoint := "https://www.tiktok.com/oembed?url=" + url.QueryEscape(normalizedURL)
		oe, ok := e.fetchOEmbed(ctx, endpoint)
		if !ok || strings.TrimSpace(oe.Title) == "" {
			return nil, false
		}
		return &MediaInfo{
			Title:      strings.TrimSpace(oe.Title),
			Uploader:   strings.TrimSpace(oe.AuthorName),
			Thumbnail:  oe.ThumbnailURL,
			Platform:   platform.TikTok,
			WebpageURL: normalizedURL,
			VideoFormats: []FormatOption{
				{ID: "best", Label: "Kualitas Terbaik", Quality: "best", Container: "MP4", Mode: "video"},
			},
			AudioFormats: defaultAudioFormats(),
		}, true
	}

	return nil, false
}

func (e *Engine) fetchOEmbed(ctx context.Context, endpoint string) (oEmbedResponse, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return oEmbedResponse{}, false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; SerbaDownload/1.0)")

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return oEmbedResponse{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oEmbedResponse{}, false
	}

	var out oEmbedResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&out); err != nil {
		return oEmbedResponse{}, false
	}
	return out, true
}

func defaultYouTubeVideoFormats() []FormatOption {
	return []FormatOption{
		{ID: "best", Label: "Kualitas Terbaik", Quality: "best", Container: "MP4", Mode: "video"},
		{ID: "1080", Label: "1080p Full HD", Quality: "1080", Container: "MP4", Resolution: "1920x1080", Mode: "video"},
		{ID: "720", Label: "720p HD", Quality: "720", Container: "MP4", Resolution: "1280x720", Mode: "video"},
		{ID: "480", Label: "480p SD", Quality: "480", Container: "MP4", Resolution: "854x480", Mode: "video"},
		{ID: "360", Label: "360p Compact", Quality: "360", Container: "MP4", Resolution: "640x360", Mode: "video"},
	}
}

type streamReadCloser struct {
	io.Reader
	closeFn func() error
}

func (s *streamReadCloser) Close() error {
	if s.closeFn != nil {
		return s.closeFn()
	}
	return nil
}

// StreamDownload streams the requested media directly to stdout/ffmpeg without saving to disk.
func (e *Engine) StreamDownload(ctx context.Context, rawURL, mode, quality string) (io.ReadCloser, string, string, error) {
	_, normalizedURL, err := platform.Detect(rawURL)
	if err != nil {
		return nil, "", "", err
	}

	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "audio" {
		return e.streamAudio(ctx, normalizedURL, quality)
	}
	return e.streamVideo(ctx, normalizedURL, quality)
}

func (e *Engine) streamAudio(ctx context.Context, normalizedURL, quality string) (io.ReadCloser, string, string, error) {
	ytArgs := []string{
		"--no-playlist",
		"--no-warnings",
		"--force-ipv4",
		"--socket-timeout", "15",
		"-f", "ba[ext=m4a]/ba/b",
		"-o", "-",
	}
	ytArgs = e.appendCookieArgs(ytArgs)
	ytArgs = append(ytArgs, "--", normalizedURL)

	var ffArgs []string
	var contentType, ext string
	switch quality {
	case "m4a":
		ffArgs = []string{"-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn", "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1"}
		contentType, ext = "audio/mp4", ".m4a"
	case "mp3-192":
		ffArgs = []string{"-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn", "-f", "mp3", "-b:a", "192k", "pipe:1"}
		contentType, ext = "audio/mpeg", ".mp3"
	default:
		ffArgs = []string{"-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn", "-f", "mp3", "-b:a", "320k", "pipe:1"}
		contentType, ext = "audio/mpeg", ".mp3"
	}

	ytCmd := exec.CommandContext(ctx, e.cfg.YtDlpPath, ytArgs...)
	ytOut, err := ytCmd.StdoutPipe()
	if err != nil {
		return nil, "", "", err
	}

	ffCmd := exec.CommandContext(ctx, e.cfg.FFmpegPath, ffArgs...)
	ffCmd.Stdin = ytOut
	ffOut, err := ffCmd.StdoutPipe()
	if err != nil {
		return nil, "", "", err
	}

	if err := ytCmd.Start(); err != nil {
		return nil, "", "", fmt.Errorf("gagal memulai yt-dlp: %w", err)
	}
	if err := ffCmd.Start(); err != nil {
		_ = ytCmd.Process.Kill()
		_ = ytCmd.Wait()
		return nil, "", "", fmt.Errorf("gagal memulai ffmpeg: %w", err)
	}
	_ = ytOut.Close()

	closer := func() error {
		_ = ffOut.Close()
		if ffCmd.Process != nil {
			_ = ffCmd.Process.Kill()
		}
		if ytCmd.Process != nil {
			_ = ytCmd.Process.Kill()
		}
		_ = ffCmd.Wait()
		_ = ytCmd.Wait()
		return nil
	}

	return &streamReadCloser{Reader: ffOut, closeFn: closer}, contentType, ext, nil
}

func (e *Engine) streamVideo(ctx context.Context, normalizedURL, quality string) (io.ReadCloser, string, string, error) {
	selector := videoFormatSelector(quality)
	resolveArgs := []string{
		"--no-playlist",
		"--no-warnings",
		"--force-ipv4",
		"--socket-timeout", "15",
		"-g",
		"-f", selector,
	}
	resolveArgs = e.appendCookieArgs(resolveArgs)
	resolveArgs = append(resolveArgs, "--", normalizedURL)

	resolveCtx, cancel := context.WithTimeout(ctx, e.cfg.MaxInspectTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	resolveCmd := exec.CommandContext(resolveCtx, e.cfg.YtDlpPath, resolveArgs...)
	resolveCmd.Stdout = &stdout
	resolveCmd.Stderr = &stderr
	if err := resolveCmd.Run(); err != nil {
		return nil, "", "", errors.New(friendlyYtDlpError(stderr.String(), err))
	}

	var urls []string
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if u := strings.TrimSpace(line); u != "" {
			urls = append(urls, u)
		}
	}

	if len(urls) >= 2 {
		ffArgs := []string{
			"-hide_banner", "-loglevel", "error",
			"-i", urls[0],
			"-i", urls[1],
			"-map", "0:v:0",
			"-map", "1:a:0",
			"-c:v", "copy",
			"-c:a", "aac",
			"-movflags", "frag_keyframe+empty_moov",
			"-f", "mp4",
			"pipe:1",
		}
		ffCmd := exec.CommandContext(ctx, e.cfg.FFmpegPath, ffArgs...)
		ffOut, err := ffCmd.StdoutPipe()
		if err != nil {
			return nil, "", "", err
		}
		if err := ffCmd.Start(); err != nil {
			return nil, "", "", fmt.Errorf("gagal memulai ffmpeg: %w", err)
		}
		closer := func() error {
			_ = ffOut.Close()
			if ffCmd.Process != nil {
				_ = ffCmd.Process.Kill()
			}
			_ = ffCmd.Wait()
			return nil
		}
		return &streamReadCloser{Reader: ffOut, closeFn: closer}, "video/mp4", ".mp4", nil
	}

	// Single-stream (progressive MP4 or direct): pipe through yt-dlp -o - so cookies/headers apply.
	ytArgs := []string{
		"--no-playlist",
		"--no-warnings",
		"--force-ipv4",
		"--socket-timeout", "15",
		"-f", selector,
		"-o", "-",
	}
	ytArgs = e.appendCookieArgs(ytArgs)
	ytArgs = append(ytArgs, "--", normalizedURL)

	ytCmd := exec.CommandContext(ctx, e.cfg.YtDlpPath, ytArgs...)
	ytOut, err := ytCmd.StdoutPipe()
	if err != nil {
		return nil, "", "", err
	}
	if err := ytCmd.Start(); err != nil {
		return nil, "", "", fmt.Errorf("gagal memulai yt-dlp: %w", err)
	}
	closer := func() error {
		_ = ytOut.Close()
		if ytCmd.Process != nil {
			_ = ytCmd.Process.Kill()
		}
		_ = ytCmd.Wait()
		return nil
	}
	return &streamReadCloser{Reader: ytOut, closeFn: closer}, "video/mp4", ".mp4", nil
}

func videoFormatSelector(quality string) string {
	height, err := strconv.Atoi(quality)
	if err == nil && height > 0 {
		return fmt.Sprintf(
			"bv*[height<=%d][ext=mp4]+ba[ext=m4a]/b[height<=%d][ext=mp4]/bv*[height<=%d]+ba/b[height<=%d]",
			height, height, height, height,
		)
	}
	return "bv*[ext=mp4]+ba[ext=m4a]/b[ext=mp4]/bv*+ba/b"
}

// BuildDownloadFilename sanitizes a video title and returns ASCII fallback + UTF-8 filename with extension.
func BuildDownloadFilename(title, ext string) (asciiName, utf8Name string) {
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return ' '
		default:
			return r
		}
	}, title)

	fields := strings.Fields(cleaned)
	base := strings.Join(fields, " ")
	base = strings.Trim(base, ". ")
	if base == "" {
		base = "serba-download"
	}
	runes := []rune(base)
	if len(runes) > 120 {
		base = strings.TrimSpace(string(runes[:120]))
	}
	utf8Name = base + ext

	var asciiBuf strings.Builder
	for _, r := range base {
		if r >= 32 && r <= 126 {
			asciiBuf.WriteRune(r)
		} else if unicode.IsSpace(r) {
			asciiBuf.WriteByte(' ')
		}
	}
	asciiBase := strings.Join(strings.Fields(asciiBuf.String()), " ")
	asciiBase = strings.Trim(asciiBase, ". ")
	if asciiBase == "" {
		asciiBase = "serba-download"
	}
	asciiName = asciiBase + ext
	return asciiName, utf8Name
}

// Download runs yt-dlp to download and optionally convert the media into targetDir.
func (e *Engine) Download(ctx context.Context, job *Job, targetDir string, onProgress func(ProgressUpdate)) (string, int64, error) {
	dlCtx, cancel := context.WithTimeout(ctx, e.cfg.MaxDownloadTimeout)
	defer cancel()

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", 0, fmt.Errorf("gagal membuat direktori unduhan: %w", err)
	}

	outputTemplate := filepath.Join(targetDir, "%(title).80B.%(ext)s")
	args := []string{
		"--no-playlist",
		"--progress",
		"--newline",
		"--no-warnings",
		"--force-ipv4",
		"--socket-timeout", "15",
		"--concurrent-fragments", "4",
		"--progress-template", "download:" + progressPrefix + "%(progress._percent_str)s|%(progress._speed_str)s|%(progress._eta_str)s|%(progress.status)s",
		"--print", "after_move:" + filePrefix + "%(filepath)s",
		"-o", outputTemplate,
	}
	args = e.appendCookieArgs(args)
	args = append(args, BuildFormatArgs(job.Mode, job.Quality)...)
	args = append(args, "--", job.URL)

	cmd := exec.CommandContext(dlCtx, e.cfg.YtDlpPath, args...)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", 0, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", 0, err
	}

	if err := cmd.Start(); err != nil {
		return "", 0, fmt.Errorf("gagal menjalankan yt-dlp: %w", err)
	}

	var (
		mu        sync.Mutex
		finalPath string
		stderrBuf bytes.Buffer
		wg        sync.WaitGroup
	)

	readStream := func(r io.Reader, captureErr bool) {
		defer wg.Done()
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if fp, ok := ExtractFinalFilePath(line); ok {
				mu.Lock()
				finalPath = fp
				mu.Unlock()
				continue
			}
			if upd, ok := ParseProgressLine(line); ok {
				if onProgress != nil {
					onProgress(upd)
				}
				continue
			}
			if strings.Contains(line, "[Merger]") || strings.Contains(line, "[ExtractAudio]") || strings.Contains(line, "[Fixup") {
				if onProgress != nil {
					onProgress(ProgressUpdate{
						Percent: 99,
						Status:  "processing",
						Stage:   "Memproses & menggabungkan media...",
					})
				}
				continue
			}
			if captureErr {
				mu.Lock()
				if stderrBuf.Len() < 8192 {
					stderrBuf.WriteString(line)
					stderrBuf.WriteByte('\n')
				}
				mu.Unlock()
			}
		}
	}

	wg.Add(2)
	go readStream(stdoutPipe, false)
	go readStream(stderrPipe, true)

	wg.Wait()
	if err := cmd.Wait(); err != nil {
		return "", 0, errors.New(friendlyYtDlpError(stderrBuf.String(), err))
	}

	mu.Lock()
	resolvedPath := finalPath
	mu.Unlock()

	if resolvedPath == "" {
		var findErr error
		resolvedPath, findErr = findNewestFile(targetDir)
		if findErr != nil {
			return "", 0, fmt.Errorf("file hasil unduhan tidak ditemukan: %w", findErr)
		}
	}

	info, err := os.Stat(resolvedPath)
	if err != nil {
		return "", 0, fmt.Errorf("gagal membaca file hasil unduhan: %w", err)
	}
	return resolvedPath, info.Size(), nil
}

func (e *Engine) appendCookieArgs(args []string) []string {
	if e.cfg.CookiesFile != "" {
		if _, err := os.Stat(e.cfg.CookiesFile); err == nil {
			args = append(args, "--cookies", e.cfg.CookiesFile)
		}
	}
	return args
}

// BuildFormatArgs returns yt-dlp format & post-processing flags for a mode and quality.
func BuildFormatArgs(mode, quality string) []string {
	if strings.EqualFold(mode, "audio") {
		switch quality {
		case "mp3-192":
			return []string{"-x", "--audio-format", "mp3", "--audio-quality", "192K"}
		case "m4a":
			return []string{"-x", "--audio-format", "m4a", "--audio-quality", "0"}
		default:
			return []string{"-x", "--audio-format", "mp3", "--audio-quality", "0"}
		}
	}

	height, err := strconv.Atoi(quality)
	if err == nil && height > 0 {
		selector := fmt.Sprintf(
			"bv*[height<=%d][ext=mp4]+ba[ext=m4a]/b[height<=%d][ext=mp4]/bv*[height<=%d]+ba/b[height<=%d]",
			height, height, height, height,
		)
		return []string{"-f", selector, "--merge-output-format", "mp4"}
	}

	return []string{
		"-f", "bv*[ext=mp4]+ba[ext=m4a]/b[ext=mp4]/bv*+ba/b",
		"--merge-output-format", "mp4",
	}
}

// ParseProgressLine parses a yt-dlp custom progress template line.
func ParseProgressLine(line string) (ProgressUpdate, bool) {
	idx := strings.Index(line, progressPrefix)
	if idx == -1 {
		return ProgressUpdate{}, false
	}
	payload := strings.TrimSpace(line[idx+len(progressPrefix):])
	parts := strings.Split(payload, "|")
	if len(parts) < 4 {
		return ProgressUpdate{}, false
	}

	pctStr := strings.TrimSpace(strings.TrimSuffix(parts[0], "%"))
	pct, err := strconv.ParseFloat(pctStr, 64)
	if err != nil {
		pct = 0
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}

	speed := cleanTemplateField(parts[1])
	eta := cleanTemplateField(parts[2])
	status := strings.TrimSpace(parts[3])

	stage := "Mengunduh media..."
	if status == "finished" {
		pct = 98
		stage = "Menyiapkan penggabungan..."
	}

	return ProgressUpdate{
		Percent: pct,
		Speed:   speed,
		ETA:     eta,
		Status:  status,
		Stage:   stage,
	}, true
}

// ExtractFinalFilePath parses the final filepath printed by yt-dlp after_move.
func ExtractFinalFilePath(line string) (string, bool) {
	idx := strings.Index(line, filePrefix)
	if idx == -1 {
		return "", false
	}
	fp := strings.TrimSpace(line[idx+len(filePrefix):])
	if fp == "" {
		return "", false
	}
	return fp, true
}

func cleanTemplateField(val string) string {
	v := strings.TrimSpace(val)
	if v == "" || v == "NA" || v == "Unknown" || v == "~" {
		return ""
	}
	return v
}

func buildVideoFormats(formats []ytDlpFormat) []FormatOption {
	options := []FormatOption{
		{
			ID:        "best",
			Label:     "Kualitas Terbaik",
			Quality:   "best",
			Container: "MP4",
			Mode:      "video",
		},
	}

	var bestAudioSize int64
	bestByHeight := make(map[int]ytDlpFormat)
	for _, f := range formats {
		if f.ACodec != "" && f.ACodec != "none" && (f.VCodec == "" || f.VCodec == "none") {
			sz := firstPositive(f.Filesize, f.FilesizeApprox)
			if sz > bestAudioSize {
				bestAudioSize = sz
			}
		}
		if f.Height <= 0 || f.VCodec == "none" {
			continue
		}
		if existing, ok := bestByHeight[f.Height]; !ok || f.TBR > existing.TBR {
			bestByHeight[f.Height] = f
		}
	}

	targets := []struct {
		height int
		label  string
	}{
		{2160, "4K Ultra HD"},
		{1440, "2K QHD"},
		{1080, "1080p Full HD"},
		{720, "720p HD"},
		{480, "480p SD"},
		{360, "360p Compact"},
	}

	for _, t := range targets {
		f, ok := bestByHeight[t.height]
		if !ok {
			continue
		}
		sz := firstPositive(f.Filesize, f.FilesizeApprox)
		if sz > 0 && f.ACodec == "none" && bestAudioSize > 0 {
			sz += bestAudioSize
		}
		res := fmt.Sprintf("%dp", t.height)
		if f.Width > 0 {
			res = fmt.Sprintf("%dx%d", f.Width, f.Height)
		}
		options = append(options, FormatOption{
			ID:         strconv.Itoa(t.height),
			Label:      t.label,
			Quality:    strconv.Itoa(t.height),
			Container:  "MP4",
			Resolution: res,
			Filesize:   sz,
			Mode:       "video",
		})
	}

	return options
}

func defaultAudioFormats() []FormatOption {
	return []FormatOption{
		{
			ID:        "mp3-320",
			Label:     "MP3 320 kbps",
			Quality:   "mp3-320",
			Container: "MP3",
			Mode:      "audio",
		},
		{
			ID:        "mp3-192",
			Label:     "MP3 192 kbps",
			Quality:   "mp3-192",
			Container: "MP3",
			Mode:      "audio",
		},
		{
			ID:        "m4a",
			Label:     "M4A Original",
			Quality:   "m4a",
			Container: "M4A",
			Mode:      "audio",
		},
	}
}

func findNewestFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var newestPath string
	var newestMod int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".ytdl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().UnixNano() >= newestMod {
			newestMod = info.ModTime().UnixNano()
			newestPath = filepath.Join(dir, name)
		}
	}
	if newestPath == "" {
		return "", errors.New("tidak ada file yang dihasilkan")
	}
	return newestPath, nil
}

func friendlyYtDlpError(stderr string, runErr error) string {
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(lower, "private") || strings.Contains(lower, "login required") || strings.Contains(lower, "sign in"):
		return "Konten bersifat privat atau membutuhkan login (tambahkan cookies.txt pada konfigurasi jika diperlukan)"
	case strings.Contains(lower, "unsupported url"):
		return "URL tidak dapat diproses oleh engine pengunduh"
	case strings.Contains(lower, "video unavailable") || strings.Contains(lower, "not available"):
		return "Media tidak tersedia atau telah dihapus"
	case strings.Contains(lower, "http error 429") || strings.Contains(lower, "rate-limit"):
		return "Permintaan dibatasi oleh platform (rate-limit). Coba lagi beberapa saat lagi"
	case stderr != "":
		lines := strings.Split(strings.TrimSpace(stderr), "\n")
		last := strings.TrimSpace(lines[len(lines)-1])
		last = strings.TrimPrefix(last, "ERROR: ")
		if last != "" {
			return last
		}
	}
	return fmt.Sprintf("proses unduhan gagal: %v", runErr)
}

func formatDuration(seconds int64) string {
	if seconds <= 0 {
		return "0:00"
	}
	h := seconds / 3600
	m := (seconds % 3600) / 60
	s := seconds % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func firstPositive(a, b int64) int64 {
	if a > 0 {
		return a
	}
	return b
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
