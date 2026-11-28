package downloader

import (
	"time"

	"github.com/theboynewbie/serba-downloader/internal/platform"
)

// MediaInfo describes inspected metadata and selectable formats for a URL.
type MediaInfo struct {
	ID           string            `json:"id"`
	Title        string            `json:"title"`
	Uploader     string            `json:"uploader"`
	Duration     int64             `json:"duration"`
	DurationText string            `json:"duration_text"`
	Thumbnail    string            `json:"thumbnail"`
	Platform       platform.Platform `json:"platform"`
	WebpageURL     string            `json:"webpage_url"`
	FormatsLoading bool              `json:"formats_loading,omitempty"`
	VideoFormats   []FormatOption    `json:"video_formats"`
	AudioFormats   []FormatOption    `json:"audio_formats"`
}

// FormatsResponse carries hydrated duration and exact file sizes for a URL.
type FormatsResponse struct {
	Duration     int64          `json:"duration"`
	DurationText string         `json:"duration_text"`
	VideoFormats []FormatOption `json:"video_formats"`
	AudioFormats []FormatOption `json:"audio_formats"`
}

// FormatOption represents a single downloadable quality preset.
type FormatOption struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Quality    string `json:"quality"`
	Container  string `json:"container"`
	Resolution string `json:"resolution,omitempty"`
	Filesize   int64  `json:"filesize,omitempty"`
	Mode       string `json:"mode"`
}

// DownloadRequest is the API payload to enqueue a download.
type DownloadRequest struct {
	URL       string `json:"url"`
	Mode      string `json:"mode"`
	Quality   string `json:"quality"`
	Title     string `json:"title,omitempty"`
	Thumbnail string `json:"thumbnail,omitempty"`
}

// JobStatus represents the lifecycle state of a download job.
type JobStatus string

const (
	StatusQueued      JobStatus = "queued"
	StatusDownloading JobStatus = "downloading"
	StatusProcessing  JobStatus = "processing"
	StatusCompleted   JobStatus = "completed"
	StatusFailed      JobStatus = "failed"
)

// Job represents an active or completed download task.
type Job struct {
	ID        string            `json:"id"`
	URL       string            `json:"url"`
	Platform  platform.Platform `json:"platform"`
	Title     string            `json:"title"`
	Thumbnail string            `json:"thumbnail,omitempty"`
	Mode      string            `json:"mode"`
	Quality   string            `json:"quality"`
	Status    JobStatus         `json:"status"`
	Progress  float64           `json:"progress"`
	Speed     string            `json:"speed,omitempty"`
	ETA       string            `json:"eta,omitempty"`
	Stage     string            `json:"stage,omitempty"`
	Filename  string            `json:"filename,omitempty"`
	FilePath  string            `json:"-"`
	FileSize  int64             `json:"file_size,omitempty"`
	Error     string            `json:"error,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// ProgressUpdate carries parsed progress telemetry from yt-dlp.
type ProgressUpdate struct {
	Percent float64
	Speed   string
	ETA     string
	Status  string
	Stage   string
}
