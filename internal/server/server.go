package server

import (
	"context"
	"io/fs"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/theboynewbie/serba-downloader/internal/config"
	"github.com/theboynewbie/serba-downloader/internal/downloader"
	"github.com/theboynewbie/serba-downloader/web"
)

const AppVersion = "1.3.0"

// Inspector abstracts metadata inspection, health checks, and direct streaming for testability.
type Inspector interface {
	Inspect(ctx context.Context, rawURL string) (*downloader.MediaInfo, error)
	FetchFormats(ctx context.Context, rawURL string) (*downloader.FormatsResponse, error)
	CheckHealth(ctx context.Context) (string, bool, error)
	StreamDownload(ctx context.Context, rawURL, mode, quality string) (*downloader.StreamResult, error)
}

// Server serves the web UI and JSON/SSE API.
type Server struct {
	cfg       config.Config
	inspector Inspector
	manager   *downloader.Manager
	handler   http.Handler
	httpClient *http.Client
}

// New constructs a configured HTTP Server.
func New(cfg config.Config, inspector Inspector, manager *downloader.Manager) *Server {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	s := &Server{
		cfg:       cfg,
		inspector: inspector,
		manager:   manager,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
					return dialer.DialContext(ctx, "tcp4", addr)
				},
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)

	staticFS, err := fs.Sub(web.FS, "static")
	if err == nil {
		fileServer := http.FileServer(http.FS(staticFS))
		mux.Handle("GET /static/", http.StripPrefix("/static/", withCacheControl(fileServer)))
	}

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("POST /api/info", s.handleInfo)
	mux.HandleFunc("POST /api/formats", s.handleFormats)
	mux.HandleFunc("POST /api/downloads", s.handleCreateDownload)
	mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	mux.HandleFunc("GET /api/jobs/{id}/events", s.handleJobEvents)
	mux.HandleFunc("GET /api/jobs/{id}/file", s.handleDownloadFile)
	mux.HandleFunc("DELETE /api/jobs/{id}", s.handleDeleteJob)
	mux.HandleFunc("GET /api/stream", s.handleStreamDownload)
	mux.HandleFunc("GET /api/stream/{filename}", s.handleStreamDownload)
	mux.HandleFunc("GET /api/thumbnail", s.handleThumbnailProxy)

	s.handler = recoverMiddleware(securityHeadersMiddleware(mux))
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.handler
}

func withCacheControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic recovered on %s %s: %v", r.Method, r.URL.Path, rec)
				writeError(w, http.StatusInternalServerError, "terjadi kesalahan internal server")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
