package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/theboynewbie/serba-downloader/internal/config"
	"github.com/theboynewbie/serba-downloader/internal/downloader"
	"github.com/theboynewbie/serba-downloader/internal/server"
)

func main() {
	cfg := config.Load()

	if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
		log.Fatalf("gagal menyiapkan direktori unduhan %s: %v", cfg.DownloadDir, err)
	}

	engine := downloader.NewEngine(cfg)
	manager := downloader.NewManager(cfg, engine)
	srv := server.New(cfg, engine, manager)

	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go manager.StartCleanup(rootCtx)

	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Serba Download berjalan di http://0.0.0.0:%s (download_dir=%s)", cfg.Port, cfg.DownloadDir)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-rootCtx.Done()
	log.Println("Mematikan server secara anggun...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("error saat shutdown: %v", err)
	}
}
