package downloader

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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

type cachedStreamURLs struct {
	urls      []string
	expiresAt time.Time
}

type inflightCall struct {
	done chan struct{}
	urls []string
	err  error
}

type cachedFormatMap struct {
	dump      *ytDlpDump
	expiresAt time.Time
}

type inflightFormatCall struct {
	done chan struct{}
	dump *ytDlpDump
	err  error
}

// StreamResult carries an open media stream and HTTP response metadata.
type StreamResult struct {
	Body          io.ReadCloser
	ContentType   string
	Ext           string
	ContentLength int64
}

// Engine wraps yt-dlp and ffmpeg execution.
type Engine struct {
	cfg            config.Config
	httpClient     *http.Client
	streamHTTP     *http.Client
	cacheMu        sync.RWMutex
	cache          map[string]cachedInspect
	streamMu       sync.Mutex
	streamCache    map[string]cachedStreamURLs
	inflight       map[string]*inflightCall
	formatMu       sync.Mutex
	formatCache    map[string]cachedFormatMap
	formatInflight map[string]*inflightFormatCall
}

// NewEngine creates a downloader Engine using the given configuration.
func NewEngine(cfg config.Config) *Engine {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	ipv4Transport := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		},
	}
	return &Engine{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout:   5 * time.Second,
			Transport: ipv4Transport,
		},
		streamHTTP: &http.Client{
			Transport: ipv4Transport,
		},
		cache:          make(map[string]cachedInspect),
		streamCache:    make(map[string]cachedStreamURLs),
		inflight:       make(map[string]*inflightCall),
		formatCache:    make(map[string]cachedFormatMap),
		formatInflight: make(map[string]*inflightFormatCall),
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
	FormatID       string            `json:"format_id"`
	Ext            string            `json:"ext"`
	URL            string            `json:"url"`
	HTTPHeaders    map[string]string `json:"http_headers"`
	VCodec         string            `json:"vcodec"`
	ACodec         string            `json:"acodec"`
	Height         int               `json:"height"`
	Width          int               `json:"width"`
	Filesize       int64             `json:"filesize"`
	FilesizeApprox int64             `json:"filesize_approx"`
	TBR            float64           `json:"tbr"`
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
		go e.prewarmFormats(plat, normalizedURL)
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
	args = e.appendYouTubeFastArgs(args, plat)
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
		VideoFormats: buildVideoFormats(dump.Formats, dur),
		AudioFormats: buildAudioFormats(dur, dump.Formats),
	}
	e.setCachedInspect(normalizedURL, info)
	e.setCachedDump(normalizedURL, &dump)
	return info, nil
}

// FetchFormats returns hydrated duration and exact file sizes, reusing any in-flight prewarm.
func (e *Engine) FetchFormats(ctx context.Context, rawURL string) (*FormatsResponse, error) {
	plat, normalizedURL, err := platform.Detect(rawURL)
	if err != nil {
		return nil, err
	}

	dump, err := e.getOrFetchDump(ctx, plat, normalizedURL)
	if err != nil {
		return nil, err
	}
	dur := int64(dump.Duration)
	return &FormatsResponse{
		Duration:     dur,
		DurationText: formatDuration(dur),
		VideoFormats: buildVideoFormats(dump.Formats, dur),
		AudioFormats: buildAudioFormats(dur, dump.Formats),
	}, nil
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
			ID:             vid,
			Title:          strings.TrimSpace(oe.Title),
			Uploader:       strings.TrimSpace(oe.AuthorName),
			Thumbnail:      thumb,
			Platform:       platform.YouTube,
			WebpageURL:     watchURL,
			FormatsLoading: true,
			VideoFormats:   defaultYouTubeVideoFormats(),
			AudioFormats:   defaultAudioFormats(),
		}, true

	case platform.TikTok:
		endpoint := "https://www.tiktok.com/oembed?url=" + url.QueryEscape(normalizedURL)
		oe, ok := e.fetchOEmbed(ctx, endpoint)
		if !ok || strings.TrimSpace(oe.Title) == "" {
			return nil, false
		}
		return &MediaInfo{
			Title:          strings.TrimSpace(oe.Title),
			Uploader:       strings.TrimSpace(oe.AuthorName),
			Thumbnail:      oe.ThumbnailURL,
			Platform:       platform.TikTok,
			WebpageURL:     normalizedURL,
			FormatsLoading: true,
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
		{ID: "2160", Label: "4K Ultra HD", Quality: "2160", Container: "MP4", Resolution: "3840x2160", Mode: "video"},
		{ID: "1440", Label: "2K QHD", Quality: "1440", Container: "MP4", Resolution: "2560x1440", Mode: "video"},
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

// StreamDownload streams the requested media directly to the client without saving to disk.
func (e *Engine) StreamDownload(ctx context.Context, rawURL, mode, quality string) (*StreamResult, error) {
	plat, normalizedURL, err := platform.Detect(rawURL)
	if err != nil {
		return nil, err
	}

	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "audio" {
		return e.streamAudio(ctx, plat, normalizedURL, quality)
	}
	return e.streamVideo(ctx, plat, normalizedURL, quality)
}

func (e *Engine) setCachedDump(key string, dump *ytDlpDump) {
	if e.formatCache == nil || dump == nil {
		return
	}
	e.formatMu.Lock()
	e.formatCache[key] = cachedFormatMap{
		dump:      dump,
		expiresAt: time.Now().Add(inspectTTL),
	}
	e.formatMu.Unlock()
}

func (e *Engine) prewarmFormats(plat platform.Platform, normalizedURL string) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	_, _ = e.getOrFetchDump(ctx, plat, normalizedURL)
}

func (e *Engine) getOrFetchDump(ctx context.Context, plat platform.Platform, normalizedURL string) (*ytDlpDump, error) {
	if e.formatCache == nil {
		return nil, errors.New("format cache unavailable")
	}

	e.formatMu.Lock()
	if entry, ok := e.formatCache[normalizedURL]; ok && time.Now().Before(entry.expiresAt) {
		dump := entry.dump
		e.formatMu.Unlock()
		return dump, nil
	}
	if call, ok := e.formatInflight[normalizedURL]; ok {
		e.formatMu.Unlock()
		select {
		case <-call.done:
			return call.dump, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &inflightFormatCall{done: make(chan struct{})}
	if e.formatInflight == nil {
		e.formatInflight = make(map[string]*inflightFormatCall)
	}
	e.formatInflight[normalizedURL] = call
	e.formatMu.Unlock()

	dump, err := e.fetchDump(ctx, plat, normalizedURL)

	e.formatMu.Lock()
	call.dump = dump
	call.err = err
	close(call.done)
	delete(e.formatInflight, normalizedURL)
	if err == nil && dump != nil {
		e.formatCache[normalizedURL] = cachedFormatMap{
			dump:      dump,
			expiresAt: time.Now().Add(inspectTTL),
		}
	}
	e.formatMu.Unlock()
	return dump, err
}

func (e *Engine) fetchDump(ctx context.Context, plat platform.Platform, normalizedURL string) (*ytDlpDump, error) {
	args := []string{
		"--dump-single-json",
		"--no-playlist",
		"--no-warnings",
		"--skip-download",
		"--force-ipv4",
		"--socket-timeout", "10",
		"--extractor-retries", "1",
	}
	args = e.appendYouTubeFastArgs(args, plat)
	args = e.appendCookieArgs(args)
	args = append(args, "--", normalizedURL)

	fetchCtx, cancel := context.WithTimeout(ctx, e.cfg.MaxInspectTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(fetchCtx, e.cfg.YtDlpPath, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, errors.New(friendlyYtDlpError(stderr.String(), err))
	}

	var dump ytDlpDump
	if err := json.Unmarshal(stdout.Bytes(), &dump); err != nil {
		return nil, err
	}
	return &dump, nil
}

// selectFormatURLs picks direct stream URL(s) and User-Agent from cached yt-dlp format metadata without spawning yt-dlp.
func selectFormatURLs(formats []ytDlpFormat, mode, quality string) ([]string, string) {
	var valid []ytDlpFormat
	for _, f := range formats {
		if strings.TrimSpace(f.URL) != "" {
			valid = append(valid, f)
		}
	}
	if len(valid) == 0 {
		return nil, ""
	}

	if strings.EqualFold(mode, "audio") {
		var bestAudio *ytDlpFormat
		for i := range valid {
			f := &valid[i]
			if f.ACodec == "" || f.ACodec == "none" {
				continue
			}
			isAudioOnly := f.VCodec == "" || f.VCodec == "none"
			if bestAudio == nil {
				bestAudio = f
				continue
			}
			bestIsAudioOnly := bestAudio.VCodec == "" || bestAudio.VCodec == "none"
			if isAudioOnly && !bestIsAudioOnly {
				bestAudio = f
				continue
			}
			if isAudioOnly == bestIsAudioOnly {
				fM4A := f.Ext == "m4a" || f.Ext == "mp4"
				bM4A := bestAudio.Ext == "m4a" || bestAudio.Ext == "mp4"
				if fM4A && !bM4A {
					bestAudio = f
				} else if fM4A == bM4A && f.TBR > bestAudio.TBR {
					bestAudio = f
				}
			}
		}
		if bestAudio != nil {
			return []string{bestAudio.URL}, bestAudio.HTTPHeaders["User-Agent"]
		}
		return nil, ""
	}

	maxH, _ := strconv.Atoi(quality)
	var bestVideo, bestAudio, bestProg *ytDlpFormat
	for i := range valid {
		f := &valid[i]
		hasVideo := f.VCodec != "" && f.VCodec != "none"
		hasAudio := f.ACodec != "" && f.ACodec != "none"

		if !hasVideo && hasAudio {
			if bestAudio == nil || preferAudioFormat(f, bestAudio) {
				bestAudio = f
			}
			continue
		}
		if !hasVideo {
			continue
		}
		if maxH > 0 && f.Height > maxH {
			continue
		}
		if hasAudio {
			if bestProg == nil || preferVideoFormat(f, bestProg) {
				bestProg = f
			}
		} else {
			if bestVideo == nil || preferVideoFormat(f, bestVideo) {
				bestVideo = f
			}
		}
	}

	if bestVideo != nil && bestAudio != nil {
		if bestProg != nil && bestProg.Height >= bestVideo.Height && bestProg.Ext == "mp4" {
			return []string{bestProg.URL}, bestProg.HTTPHeaders["User-Agent"]
		}
		ua := bestVideo.HTTPHeaders["User-Agent"]
		if ua == "" {
			ua = bestAudio.HTTPHeaders["User-Agent"]
		}
		return []string{bestVideo.URL, bestAudio.URL}, ua
	}
	if bestProg != nil {
		return []string{bestProg.URL}, bestProg.HTTPHeaders["User-Agent"]
	}
	if bestVideo != nil && bestAudio == nil {
		return []string{bestVideo.URL}, bestVideo.HTTPHeaders["User-Agent"]
	}
	return nil, ""
}

func preferVideoFormat(cand, cur *ytDlpFormat) bool {
	if cand.Height != cur.Height {
		return cand.Height > cur.Height
	}
	candMP4 := cand.Ext == "mp4"
	curMP4 := cur.Ext == "mp4"
	if candMP4 != curMP4 {
		return candMP4
	}
	return cand.TBR > cur.TBR
}

func preferAudioFormat(cand, cur *ytDlpFormat) bool {
	candM4A := cand.Ext == "m4a" || cand.Ext == "mp4"
	curM4A := cur.Ext == "m4a" || cur.Ext == "mp4"
	if candM4A != curM4A {
		return candM4A
	}
	return cand.TBR > cur.TBR
}

func (e *Engine) resolveStreamURLs(ctx context.Context, plat platform.Platform, normalizedURL, mode, quality string) ([]string, string, error) {
	if dump, err := e.getOrFetchDump(ctx, plat, normalizedURL); err == nil && dump != nil {
		if urls, ua := selectFormatURLs(dump.Formats, mode, quality); len(urls) > 0 {
			return urls, ua, nil
		}
	}

	var selector string
	if mode == "audio" {
		selector = "ba[ext=m4a]/ba/b"
	} else {
		selector = videoFormatSelector(quality)
	}
	cacheKey := normalizedURL + "|" + mode + "|" + selector

	if e.streamCache != nil {
		e.streamMu.Lock()
		if entry, ok := e.streamCache[cacheKey]; ok && time.Now().Before(entry.expiresAt) {
			urls := append([]string(nil), entry.urls...)
			e.streamMu.Unlock()
			return urls, "", nil
		}
		if call, ok := e.inflight[cacheKey]; ok {
			e.streamMu.Unlock()
			select {
			case <-call.done:
				return append([]string(nil), call.urls...), "", call.err
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
		}
		call := &inflightCall{done: make(chan struct{})}
		if e.inflight == nil {
			e.inflight = make(map[string]*inflightCall)
		}
		e.inflight[cacheKey] = call
		e.streamMu.Unlock()

		urls, err := e.runYtDlpGetURLs(ctx, plat, normalizedURL, selector)

		e.streamMu.Lock()
		call.urls = urls
		call.err = err
		close(call.done)
		delete(e.inflight, cacheKey)
		if err == nil && len(urls) > 0 {
			if e.streamCache == nil {
				e.streamCache = make(map[string]cachedStreamURLs)
			}
			e.streamCache[cacheKey] = cachedStreamURLs{
				urls:      urls,
				expiresAt: time.Now().Add(inspectTTL),
			}
		}
		e.streamMu.Unlock()
		return urls, "", err
	}

	urls, err := e.runYtDlpGetURLs(ctx, plat, normalizedURL, selector)
	return urls, "", err
}

func (e *Engine) runYtDlpGetURLs(ctx context.Context, plat platform.Platform, normalizedURL, selector string) ([]string, error) {
	resolveArgs := []string{
		"--no-playlist",
		"--no-warnings",
		"--no-check-formats",
		"--force-ipv4",
		"--socket-timeout", "10",
		"-g",
		"-f", selector,
	}
	resolveArgs = e.appendYouTubeFastArgs(resolveArgs, plat)
	resolveArgs = e.appendCookieArgs(resolveArgs)
	resolveArgs = append(resolveArgs, "--", normalizedURL)

	resolveCtx, cancel := context.WithTimeout(ctx, e.cfg.MaxInspectTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(resolveCtx, e.cfg.YtDlpPath, resolveArgs...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, errors.New(friendlyYtDlpError(stderr.String(), err))
	}

	var urls []string
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if u := strings.TrimSpace(line); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return nil, errors.New("tidak dapat menemukan URL stream media")
	}
	return urls, nil
}

func (e *Engine) proxyHTTPStream(ctx context.Context, mediaURL, userAgent, contentType, ext string) (*StreamResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return nil, err
	}
	if userAgent == "" {
		userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	}
	req.Header.Set("User-Agent", userAgent)

	client := e.streamHTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gagal menghubungkan ke sumber media: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("sumber media mengembalikan status %d", resp.StatusCode)
	}

	return &StreamResult{
		Body:          resp.Body,
		ContentType:   contentType,
		Ext:           ext,
		ContentLength: resp.ContentLength,
	}, nil
}

func (e *Engine) streamAudio(ctx context.Context, plat platform.Platform, normalizedURL, quality string) (*StreamResult, error) {
	urls, ua, err := e.resolveStreamURLs(ctx, plat, normalizedURL, "audio", quality)
	if err != nil {
		return nil, err
	}
	audioURL := urls[len(urls)-1]

	var uaArgs []string
	if ua != "" {
		uaArgs = []string{"-user_agent", ua}
	}

	var ffArgs []string
	var contentType, ext string
	switch quality {
	case "m4a":
		if strings.Contains(audioURL, "mime=audio%2Fmp4") || strings.Contains(audioURL, ".m4a") {
			if res, err := e.proxyHTTPStream(ctx, audioURL, ua, "audio/mp4", ".m4a"); err == nil {
				return res, nil
			}
		}
		ffArgs = append(ffArgs, "-hide_banner", "-loglevel", "error")
		ffArgs = append(ffArgs, uaArgs...)
		ffArgs = append(ffArgs,
			"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "2",
			"-probesize", "32768", "-analyzeduration", "500000",
			"-i", audioURL,
			"-vn", "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1",
		)
		contentType, ext = "audio/mp4", ".m4a"
	case "mp3-192":
		ffArgs = append(ffArgs, "-hide_banner", "-loglevel", "error")
		ffArgs = append(ffArgs, uaArgs...)
		ffArgs = append(ffArgs,
			"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "2",
			"-probesize", "32768", "-analyzeduration", "500000",
			"-i", audioURL,
			"-vn", "-f", "mp3", "-b:a", "192k", "pipe:1",
		)
		contentType, ext = "audio/mpeg", ".mp3"
	default:
		ffArgs = append(ffArgs, "-hide_banner", "-loglevel", "error")
		ffArgs = append(ffArgs, uaArgs...)
		ffArgs = append(ffArgs,
			"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "2",
			"-probesize", "32768", "-analyzeduration", "500000",
			"-i", audioURL,
			"-vn", "-f", "mp3", "-b:a", "320k", "pipe:1",
		)
		contentType, ext = "audio/mpeg", ".mp3"
	}

	ffCmd := exec.CommandContext(ctx, e.cfg.FFmpegPath, ffArgs...)
	ffOut, err := ffCmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := ffCmd.Start(); err != nil {
		return nil, fmt.Errorf("gagal memulai ffmpeg: %w", err)
	}

	closer := func() error {
		_ = ffOut.Close()
		if ffCmd.Process != nil {
			_ = ffCmd.Process.Kill()
		}
		_ = ffCmd.Wait()
		return nil
	}

	return &StreamResult{
		Body:        &streamReadCloser{Reader: ffOut, closeFn: closer},
		ContentType: contentType,
		Ext:         ext,
	}, nil
}

func (e *Engine) streamVideo(ctx context.Context, plat platform.Platform, normalizedURL, quality string) (*StreamResult, error) {
	urls, ua, err := e.resolveStreamURLs(ctx, plat, normalizedURL, "video", quality)
	if err != nil {
		return nil, err
	}

	if len(urls) >= 2 {
		audioCodec := "aac"
		if strings.Contains(urls[1], "mime=audio%2Fmp4") || strings.Contains(urls[1], ".m4a") {
			audioCodec = "copy"
		}
		var uaArgs []string
		if ua != "" {
			uaArgs = []string{"-user_agent", ua}
		}
		ffArgs := []string{
			"-hide_banner", "-loglevel", "error",
			"-fflags", "+nobuffer+genpts", "-flags", "low_delay",
		}
		ffArgs = append(ffArgs, uaArgs...)
		ffArgs = append(ffArgs,
			"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "2",
			"-probesize", "32768", "-analyzeduration", "500000",
			"-i", urls[0],
		)
		ffArgs = append(ffArgs, uaArgs...)
		ffArgs = append(ffArgs,
			"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "2",
			"-probesize", "32768", "-analyzeduration", "500000",
			"-i", urls[1],
			"-map", "0:v:0",
			"-map", "1:a:0",
			"-c:v", "copy",
			"-c:a", audioCodec,
			"-movflags", "frag_keyframe+empty_moov",
			"-f", "mp4",
			"pipe:1",
		)
		ffCmd := exec.CommandContext(ctx, e.cfg.FFmpegPath, ffArgs...)
		ffOut, err := ffCmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := ffCmd.Start(); err != nil {
			return nil, fmt.Errorf("gagal memulai ffmpeg: %w", err)
		}
		closer := func() error {
			_ = ffOut.Close()
			if ffCmd.Process != nil {
				_ = ffCmd.Process.Kill()
			}
			_ = ffCmd.Wait()
			return nil
		}
		return &StreamResult{
			Body:        &streamReadCloser{Reader: ffOut, closeFn: closer},
			ContentType: "video/mp4",
			Ext:         ".mp4",
		}, nil
	}

	// Single-stream URL: proxy directly via IPv4 HTTP client (zero extra yt-dlp process).
	if res, err := e.proxyHTTPStream(ctx, urls[0], ua, "video/mp4", ".mp4"); err == nil {
		return res, nil
	}

	// Fallback: stream through yt-dlp -o - if direct HTTP needs custom cookies/headers.
	selector := videoFormatSelector(quality)
	ytArgs := []string{
		"--no-playlist",
		"--no-warnings",
		"--force-ipv4",
		"--socket-timeout", "10",
		"-f", selector,
		"-o", "-",
	}
	ytArgs = e.appendYouTubeFastArgs(ytArgs, plat)
	ytArgs = e.appendCookieArgs(ytArgs)
	ytArgs = append(ytArgs, "--", normalizedURL)

	ytCmd := exec.CommandContext(ctx, e.cfg.YtDlpPath, ytArgs...)
	ytOut, err := ytCmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := ytCmd.Start(); err != nil {
		return nil, fmt.Errorf("gagal memulai yt-dlp: %w", err)
	}
	closer := func() error {
		_ = ytOut.Close()
		if ytCmd.Process != nil {
			_ = ytCmd.Process.Kill()
		}
		_ = ytCmd.Wait()
		return nil
	}
	return &StreamResult{
		Body:        &streamReadCloser{Reader: ytOut, closeFn: closer},
		ContentType: "video/mp4",
		Ext:         ".mp4",
	}, nil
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

func (e *Engine) appendYouTubeFastArgs(args []string, plat platform.Platform) []string {
	if plat == platform.YouTube && e.cfg.CookiesFile == "" {
		args = append(args, "--extractor-args", "youtube:player_client=android_vr,ios,web")
	}
	return args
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

func estimateFormatSize(f ytDlpFormat, durationSec int64) int64 {
	if sz := firstPositive(f.Filesize, f.FilesizeApprox); sz > 0 {
		return sz
	}
	if durationSec > 0 && f.TBR > 0 {
		return int64(f.TBR * 1000.0 / 8.0 * float64(durationSec))
	}
	return 0
}

func buildVideoFormats(formats []ytDlpFormat, durationSec int64) []FormatOption {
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
			sz := estimateFormatSize(f, durationSec)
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

	var highestSize int64
	for _, t := range targets {
		f, ok := bestByHeight[t.height]
		if !ok {
			continue
		}
		sz := estimateFormatSize(f, durationSec)
		if sz > 0 && f.ACodec == "none" && bestAudioSize > 0 {
			sz += bestAudioSize
		}
		if highestSize == 0 && sz > 0 {
			highestSize = sz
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
	if highestSize > 0 {
		options[0].Filesize = highestSize
	}

	return options
}

func buildAudioFormats(durationSec int64, formats []ytDlpFormat) []FormatOption {
	var m4aSize int64
	for _, f := range formats {
		if f.ACodec != "" && f.ACodec != "none" && (f.VCodec == "" || f.VCodec == "none") {
			if sz := estimateFormatSize(f, durationSec); sz > m4aSize {
				m4aSize = sz
			}
		}
	}
	var mp3_320, mp3_192 int64
	if durationSec > 0 {
		mp3_320 = durationSec * 320 * 1000 / 8
		mp3_192 = durationSec * 192 * 1000 / 8
		if m4aSize == 0 {
			m4aSize = durationSec * 128 * 1000 / 8
		}
	}
	return []FormatOption{
		{
			ID:        "mp3-320",
			Label:     "MP3 320 kbps",
			Quality:   "mp3-320",
			Container: "MP3",
			Filesize:  mp3_320,
			Mode:      "audio",
		},
		{
			ID:        "mp3-192",
			Label:     "MP3 192 kbps",
			Quality:   "mp3-192",
			Container: "MP3",
			Filesize:  mp3_192,
			Mode:      "audio",
		},
		{
			ID:        "m4a",
			Label:     "M4A Original",
			Quality:   "m4a",
			Container: "M4A",
			Filesize:  m4aSize,
			Mode:      "audio",
		},
	}
}

func defaultAudioFormats() []FormatOption {
	return buildAudioFormats(0, nil)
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
