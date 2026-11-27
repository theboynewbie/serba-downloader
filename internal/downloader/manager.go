package downloader

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/theboynewbie/serba-downloader/internal/config"
	"github.com/theboynewbie/serba-downloader/internal/platform"
)

var ErrJobNotFound = errors.New("pekerjaan unduhan tidak ditemukan")

// Runner abstracts media download execution for testability.
type Runner interface {
	Download(ctx context.Context, job *Job, targetDir string, onProgress func(ProgressUpdate)) (string, int64, error)
}

// Manager coordinates download jobs, concurrency limits, SSE subscribers, and TTL cleanup.
type Manager struct {
	cfg    config.Config
	runner Runner
	sem    chan struct{}

	mu   sync.RWMutex
	jobs map[string]*Job
	subs map[string]map[chan Job]struct{}
}

// NewManager creates a Manager with bounded concurrency.
func NewManager(cfg config.Config, runner Runner) *Manager {
	maxConc := cfg.MaxConcurrent
	if maxConc <= 0 {
		maxConc = 3
	}
	return &Manager{
		cfg:    cfg,
		runner: runner,
		sem:    make(chan struct{}, maxConc),
		jobs:   make(map[string]*Job),
		subs:   make(map[string]map[chan Job]struct{}),
	}
}

// CreateJob validates the request, registers a job, and dispatches background execution.
func (m *Manager) CreateJob(req DownloadRequest) (*Job, error) {
	plat, normalizedURL, err := platform.Detect(req.URL)
	if err != nil {
		return nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "audio" {
		mode = "video"
	}
	quality := strings.TrimSpace(req.Quality)
	if quality == "" {
		if mode == "audio" {
			quality = "mp3-320"
		} else {
			quality = "best"
		}
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = string(plat) + " media"
	}

	now := time.Now()
	job := &Job{
		ID:        newJobID(),
		URL:       normalizedURL,
		Platform:  plat,
		Title:     title,
		Thumbnail: strings.TrimSpace(req.Thumbnail),
		Mode:      mode,
		Quality:   quality,
		Status:    StatusQueued,
		Progress:  0,
		Stage:     "Dalam antrean...",
		CreatedAt: now,
		UpdatedAt: now,
	}

	m.mu.Lock()
	m.jobs[job.ID] = job
	snapshot := *job
	m.mu.Unlock()

	go m.runJob(job.ID)
	return &snapshot, nil
}

func (m *Manager) runJob(jobID string) {
	m.sem <- struct{}{}
	defer func() { <-m.sem }()

	job, ok := m.GetJob(jobID)
	if !ok {
		return
	}

	m.updateJob(jobID, func(j *Job) {
		j.Status = StatusDownloading
		j.Stage = "Memulai pengunduhan..."
	})

	targetDir := filepath.Join(m.cfg.DownloadDir, jobID)
	filePath, fileSize, err := m.runner.Download(context.Background(), &job, targetDir, func(upd ProgressUpdate) {
		m.updateJob(jobID, func(j *Job) {
			if upd.Status == "processing" {
				j.Status = StatusProcessing
			} else {
				j.Status = StatusDownloading
			}
			if upd.Percent > j.Progress {
				j.Progress = upd.Percent
			}
			if upd.Speed != "" {
				j.Speed = upd.Speed
			}
			if upd.ETA != "" {
				j.ETA = upd.ETA
			}
			if upd.Stage != "" {
				j.Stage = upd.Stage
			}
		})
	})

	if err != nil {
		_ = os.RemoveAll(targetDir)
		m.updateJob(jobID, func(j *Job) {
			j.Status = StatusFailed
			j.Error = err.Error()
			j.Stage = "Gagal"
			j.Speed = ""
			j.ETA = ""
		})
		return
	}

	m.updateJob(jobID, func(j *Job) {
		j.Status = StatusCompleted
		j.Progress = 100
		j.Stage = "Siap diunduh"
		j.Speed = ""
		j.ETA = ""
		j.FilePath = filePath
		j.Filename = filepath.Base(filePath)
		j.FileSize = fileSize
	})
}

func (m *Manager) updateJob(jobID string, mutate func(*Job)) {
	m.mu.Lock()
	job, exists := m.jobs[jobID]
	if !exists {
		m.mu.Unlock()
		return
	}
	mutate(job)
	job.UpdatedAt = time.Now()
	snapshot := *job

	var listeners []chan Job
	for ch := range m.subs[jobID] {
		listeners = append(listeners, ch)
	}
	m.mu.Unlock()

	for _, ch := range listeners {
		select {
		case ch <- snapshot:
		default:
			// Drop stale progress frame if subscriber is slow.
		}
	}
}

// GetJob returns a copy of a job by ID.
func (m *Manager) GetJob(jobID string) (Job, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	job, ok := m.jobs[jobID]
	if !ok {
		return Job{}, false
	}
	return *job, true
}

// ListJobs returns all jobs sorted newest-first.
func (m *Manager) ListJobs() []Job {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, *j)
	}
	sort.Slice(out, func(i, k int) bool {
		return out[i].CreatedAt.After(out[k].CreatedAt)
	})
	return out
}

// ActiveCount returns the number of queued, downloading, or processing jobs.
func (m *Manager) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	count := 0
	for _, j := range m.jobs {
		if j.Status == StatusQueued || j.Status == StatusDownloading || j.Status == StatusProcessing {
			count++
		}
	}
	return count
}

// DeleteJob removes a job record and deletes its downloaded files from disk.
func (m *Manager) DeleteJob(jobID string) error {
	m.mu.Lock()
	if _, ok := m.jobs[jobID]; !ok {
		m.mu.Unlock()
		return ErrJobNotFound
	}
	delete(m.jobs, jobID)
	m.mu.Unlock()

	return os.RemoveAll(filepath.Join(m.cfg.DownloadDir, jobID))
}

// Subscribe registers a listener channel for updates on a specific job.
func (m *Manager) Subscribe(jobID string) (<-chan Job, func()) {
	ch := make(chan Job, 16)

	m.mu.Lock()
	if m.subs[jobID] == nil {
		m.subs[jobID] = make(map[chan Job]struct{})
	}
	m.subs[jobID][ch] = struct{}{}
	if job, ok := m.jobs[jobID]; ok {
		ch <- *job
	}
	m.mu.Unlock()

	cancel := func() {
		m.mu.Lock()
		if set, ok := m.subs[jobID]; ok {
			delete(set, ch)
			if len(set) == 0 {
				delete(m.subs, jobID)
			}
		}
		m.mu.Unlock()
		close(ch)
	}
	return ch, cancel
}

// StartCleanup periodically removes expired completed or failed jobs and their files.
func (m *Manager) StartCleanup(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.cleanupExpired(time.Now())
		}
	}
}

func (m *Manager) cleanupExpired(now time.Time) {
	ttl := m.cfg.FileTTL
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}

	var expired []string
	m.mu.RLock()
	for id, job := range m.jobs {
		if (job.Status == StatusCompleted || job.Status == StatusFailed) && now.Sub(job.UpdatedAt) > ttl {
			expired = append(expired, id)
		}
	}
	m.mu.RUnlock()

	for _, id := range expired {
		_ = m.DeleteJob(id)
	}
}

func newJobID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().Format("20060102150405.000")
	}
	return hex.EncodeToString(b[:])
}
