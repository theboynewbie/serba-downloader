package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for Serba Download.
type Config struct {
	Port               string
	DownloadDir        string
	FileTTL            time.Duration
	MaxConcurrent      int
	CookiesFile        string
	YtDlpPath          string
	FFmpegPath         string
	MaxInspectTimeout  time.Duration
	MaxDownloadTimeout time.Duration
}

// Load reads configuration from environment variables with sensible defaults.
func Load() Config {
	defaultDir := filepath.Join(os.TempDir(), "serba-download")
	if _, err := os.Stat("/data"); err == nil {
		defaultDir = "/data/downloads"
	}

	return Config{
		Port:               getEnv("PORT", "8080"),
		DownloadDir:        getEnv("DOWNLOAD_DIR", defaultDir),
		FileTTL:            getDurationEnv("FILE_TTL", 30*time.Minute),
		MaxConcurrent:      getIntEnv("MAX_CONCURRENT", 3, 1, 16),
		CookiesFile:        strings.TrimSpace(os.Getenv("COOKIES_FILE")),
		YtDlpPath:          getEnv("YT_DLP_PATH", "yt-dlp"),
		FFmpegPath:         getEnv("FFMPEG_PATH", "ffmpeg"),
		MaxInspectTimeout:  getDurationEnv("MAX_INSPECT_TIMEOUT", 45*time.Second),
		MaxDownloadTimeout: getDurationEnv("MAX_DOWNLOAD_TIMEOUT", 30*time.Minute),
	}
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getDurationEnv(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func getIntEnv(key string, fallback, minVal, maxVal int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	if n < minVal {
		return minVal
	}
	if n > maxVal {
		return maxVal
	}
	return n
}
