package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/theboynewbie/serba-downloader/internal/downloader"
	"github.com/theboynewbie/serba-downloader/internal/platform"
	"github.com/theboynewbie/serba-downloader/web"
)

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := web.FS.ReadFile("templates/index.html")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "halaman tidak tersedia")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	ytDlpVer, ffmpegOK, err := s.inspector.CheckHealth(ctx)
	status := "ok"
	if err != nil {
		status = "degraded"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":      status,
		"app":         "Serba Download",
		"version":     AppVersion,
		"yt_dlp":      ytDlpVer,
		"ffmpeg":      ffmpegOK,
		"active_jobs": s.manager.ActiveCount(),
	})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	info, err := s.inspector.Inspect(r.Context(), req.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleFormats(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	formats, err := s.inspector.FetchFormats(r.Context(), req.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, formats)
}

func (s *Server) handleCreateDownload(w http.ResponseWriter, r *http.Request) {
	var req downloader.DownloadRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	job, err := s.manager.CreateJob(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleListJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"jobs": s.manager.ListJobs(),
	})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, ok := s.manager.GetJob(id)
	if !ok {
		writeError(w, http.StatusNotFound, "pekerjaan tidak ditemukan")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.manager.GetJob(id); !ok {
		writeError(w, http.StatusNotFound, "pekerjaan tidak ditemukan")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming tidak didukung")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, cancel := s.manager.Subscribe(id)
	defer cancel()

	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case job, open := <-ch:
			if !open {
				return
			}
			payload, err := json.Marshal(job)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: progress\ndata: %s\n\n", payload)
			flusher.Flush()

			if job.Status == downloader.StatusCompleted || job.Status == downloader.StatusFailed {
				return
			}
		}
	}
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, ok := s.manager.GetJob(id)
	if !ok {
		writeError(w, http.StatusNotFound, "pekerjaan tidak ditemukan")
		return
	}
	if job.Status != downloader.StatusCompleted || job.FilePath == "" {
		writeError(w, http.StatusConflict, "file belum selesai diproses")
		return
	}

	cleanPath := filepath.Clean(job.FilePath)
	if _, err := os.Stat(cleanPath); err != nil {
		writeError(w, http.StatusNotFound, "file sudah kedaluwarsa atau dihapus")
		return
	}

	safeName := sanitizeFilename(job.Filename)
	w.Header().Set("Content-Disposition", formatContentDisposition(safeName, safeName))
	http.ServeFile(w, r, cleanPath)
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.manager.DeleteJob(id); err != nil {
		if errors.Is(err, downloader.ErrJobNotFound) {
			writeError(w, http.StatusNotFound, "pekerjaan tidak ditemukan")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleStreamDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rawURL := strings.TrimSpace(q.Get("url"))
	mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))
	if mode != "audio" {
		mode = "video"
	}
	quality := strings.TrimSpace(q.Get("quality"))
	if quality == "" {
		if mode == "audio" {
			quality = "mp3-320"
		} else {
			quality = "best"
		}
	}
	title := strings.TrimSpace(q.Get("title"))

	plat, normalizedURL, err := platform.Detect(rawURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if title == "" {
		if info, inspectErr := s.inspector.Inspect(r.Context(), normalizedURL); inspectErr == nil && info != nil {
			title = info.Title
		}
		if title == "" {
			title = string(plat) + "-media"
		}
	}

	res, err := s.inspector.StreamDownload(r.Context(), normalizedURL, mode, quality)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer res.Body.Close()

	// Read first chunk before committing response headers so startup errors return clean JSON.
	buf := make([]byte, 1024)
	n, readErr := res.Body.Read(buf)
	if n == 0 && readErr != nil {
		writeError(w, http.StatusBadGateway, "gagal memulai streaming media dari platform")
		return
	}

	asciiName, utf8Name := downloader.BuildDownloadFilename(title, res.Ext)
	w.Header().Set("Content-Type", res.ContentType)
	w.Header().Set("Content-Disposition", formatContentDisposition(asciiName, utf8Name))
	if res.ContentLength > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if n > 0 {
		if _, err := w.Write(buf[:n]); err != nil {
			return
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	if readErr == nil {
		_, _ = io.Copy(w, res.Body)
	}
}

func (s *Server) handleThumbnailProxy(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		writeError(w, http.StatusBadRequest, "parameter url wajib diisi")
		return
	}

	parsed, err := url.Parse(rawURL)
	if err != nil || strings.ToLower(parsed.Scheme) != "https" || parsed.Hostname() == "" {
		writeError(w, http.StatusBadRequest, "url thumbnail tidak valid")
		return
	}

	if err := validatePublicHost(r.Context(), parsed.Hostname()); err != nil {
		writeError(w, http.StatusForbidden, "host thumbnail tidak diizinkan")
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, parsed.String(), nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, "gagal membuat permintaan thumbnail")
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; SerbaDownload/1.0)")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "gagal mengambil thumbnail")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, "thumbnail tidak tersedia")
		return
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "image/") {
		writeError(w, http.StatusUnsupportedMediaType, "konten bukan gambar")
		return
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=1800")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 5<<20))
}

func validatePublicHost(ctx context.Context, host string) error {
	if strings.EqualFold(host, "localhost") {
		return errors.New("localhost blocked")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return errors.New("private IP blocked")
		}
		return nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return errors.New("dns lookup failed")
	}
	for _, addr := range ips {
		if isBlockedIP(addr.IP) {
			return errors.New("resolved to private IP")
		}
	}
	return nil
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
}

func decodeJSONBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return errors.New("payload JSON tidak valid")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func sanitizeFilename(name string) string {
	base := filepath.Base(name)
	replacer := strings.NewReplacer(`"`, "", "\r", "", "\n", "", "\\", "_")
	cleaned := strings.TrimSpace(replacer.Replace(base))
	if cleaned == "" || cleaned == "." {
		return "download"
	}
	return cleaned
}

func formatContentDisposition(asciiName, utf8Name string) string {
	safeASCII := strings.NewReplacer(`"`, "", "\r", "", "\n", "", "\\", "_").Replace(asciiName)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, safeASCII, encodeRFC5987(utf8Name))
}

// encodeRFC5987 percent-encodes all bytes except RFC 5987 attr-char.
func encodeRFC5987(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s) * 2)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isRFC5987AttrChar(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0F])
		}
	}
	return b.String()
}

func isRFC5987AttrChar(c byte) bool {
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '!', '#', '$', '&', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}
