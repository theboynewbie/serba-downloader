(function () {
  'use strict';

  const state = {
    media: null,
    mode: 'video',
    quality: 'best',
    jobs: new Map(),
    streams: new Map(),
    autoDownloaded: new Set(),
  };

  const el = {
    themeToggle: document.getElementById('themeToggle'),
    engineDot: document.getElementById('engineDot'),
    engineLabel: document.getElementById('engineLabel'),
    inspectForm: document.getElementById('inspectForm'),
    urlInput: document.getElementById('urlInput'),
    pasteBtn: document.getElementById('pasteBtn'),
    clearBtn: document.getElementById('clearBtn'),
    analyzeBtn: document.getElementById('analyzeBtn'),
    analyzeSpinner: document.getElementById('analyzeSpinner'),
    errorBanner: document.getElementById('errorBanner'),
    platformTags: document.querySelectorAll('.plat-tag'),
    inspectorCard: document.getElementById('inspectorCard'),
    mediaThumb: document.getElementById('mediaThumb'),
    thumbFallback: document.getElementById('thumbFallback'),
    mediaDuration: document.getElementById('mediaDuration'),
    mediaPlatform: document.getElementById('mediaPlatform'),
    mediaUploader: document.getElementById('mediaUploader'),
    mediaTitle: document.getElementById('mediaTitle'),
    segBtns: document.querySelectorAll('.seg-btn'),
    formatList: document.getElementById('formatList'),
    downloadBtn: document.getElementById('downloadBtn'),
    jobCount: document.getElementById('jobCount'),
    emptyQueue: document.getElementById('emptyQueue'),
    jobList: document.getElementById('jobList'),
  };

  // Theme toggle
  el.themeToggle.addEventListener('click', () => {
    const current = document.documentElement.getAttribute('data-theme');
    const next = current === 'dark' ? 'light' : 'dark';
    document.documentElement.setAttribute('data-theme', next);
    localStorage.setItem('serba-theme', next);
  });

  // Platform auto-detection in URL input
  function detectClientPlatform(raw) {
    try {
      const u = new URL(raw.trim());
      const host = u.hostname.toLowerCase().replace(/^(www\.|m\.|mobile\.)/, '');
      if (['youtube.com', 'youtu.be', 'music.youtube.com', 'youtube-nocookie.com'].includes(host)) return 'youtube';
      if (['instagram.com', 'instagr.am'].includes(host)) return 'instagram';
      if (['tiktok.com', 'vm.tiktok.com', 'vt.tiktok.com'].includes(host)) return 'tiktok';
      if (['threads.net', 'threads.com'].includes(host)) return 'threads';
    } catch (_) {
      return null;
    }
    return null;
  }

  function syncInputUI() {
    const val = el.urlInput.value.trim();
    el.clearBtn.classList.toggle('hidden', val.length === 0);
    const detected = detectClientPlatform(val);
    el.platformTags.forEach((tag) => {
      tag.classList.toggle('active', tag.dataset.platform === detected);
    });
  }

  el.urlInput.addEventListener('input', () => {
    hideError();
    syncInputUI();
  });

  el.pasteBtn.addEventListener('click', async () => {
    try {
      const text = await navigator.clipboard.readText();
      if (text) {
        el.urlInput.value = text.trim();
        syncInputUI();
        el.urlInput.focus();
      }
    } catch (_) {
      el.urlInput.focus();
    }
  });

  el.clearBtn.addEventListener('click', resetInspector);

  function resetInspector() {
    el.urlInput.value = '';
    state.media = null;
    el.inspectorCard.classList.add('hidden');
    hideError();
    syncInputUI();
    el.urlInput.focus();
  }

  // Global keyboard shortcuts
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      resetInspector();
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'v') {
      const active = document.activeElement;
      if (active && (active.tagName === 'INPUT' || active.tagName === 'TEXTAREA')) return;
      el.urlInput.focus();
    }
  });

  // Analyze URL
  el.inspectForm.addEventListener('submit', async (e) => {
    e.preventDefault();
    const url = el.urlInput.value.trim();
    if (!url) {
      showError('Masukkan tautan YouTube, Instagram, TikTok, atau Threads terlebih dahulu.');
      return;
    }

    setAnalyzing(true);
    hideError();

    try {
      const res = await fetch('/api/info', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url }),
      });
      const data = await res.json();
      if (!res.ok) {
        throw new Error(data.error || 'Gagal menganalisis tautan.');
      }
      renderMediaInspector(data);
    } catch (err) {
      showError(err.message);
      el.inspectorCard.classList.add('hidden');
    } finally {
      setAnalyzing(false);
    }
  });

  function setAnalyzing(loading) {
    el.analyzeBtn.disabled = loading;
    el.analyzeSpinner.classList.toggle('hidden', !loading);
    el.analyzeBtn.querySelector('.btn-label').textContent = loading ? 'Menganalisis...' : 'Analisis';
  }

  function showError(msg) {
    el.errorBanner.textContent = msg;
    el.errorBanner.classList.remove('hidden');
  }

  function hideError() {
    el.errorBanner.classList.add('hidden');
    el.errorBanner.textContent = '';
  }

  function renderMediaInspector(info) {
    state.media = info;
    state.mode = 'video';
    state.quality = 'best';

    el.mediaTitle.textContent = info.title || 'Media';
    el.mediaPlatform.textContent = (info.platform || '').toUpperCase();
    el.mediaUploader.textContent = info.uploader || '';
    el.mediaDuration.textContent = info.duration_text || '0:00';

    if (info.thumbnail) {
      el.thumbFallback.classList.add('hidden');
      el.mediaThumb.classList.remove('hidden');
      el.mediaThumb.src = '/api/thumbnail?url=' + encodeURIComponent(info.thumbnail);
      el.mediaThumb.onerror = () => {
        el.mediaThumb.classList.add('hidden');
        el.thumbFallback.classList.remove('hidden');
      };
    } else {
      el.mediaThumb.classList.add('hidden');
      el.thumbFallback.classList.remove('hidden');
    }

    updateSegmentedUI();
    renderFormatOptions();
    el.inspectorCard.classList.remove('hidden');
  }

  el.segBtns.forEach((btn) => {
    btn.addEventListener('click', () => {
      const mode = btn.dataset.mode;
      if (state.mode === mode) return;
      state.mode = mode;
      state.quality = mode === 'audio' ? 'mp3-320' : 'best';
      updateSegmentedUI();
      renderFormatOptions();
    });
  });

  function updateSegmentedUI() {
    el.segBtns.forEach((btn) => {
      const active = btn.dataset.mode === state.mode;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-selected', String(active));
    });
  }

  function renderFormatOptions() {
    if (!state.media) return;
    const list = state.mode === 'audio' ? state.media.audio_formats : state.media.video_formats;
    el.formatList.innerHTML = '';

    (list || []).forEach((opt) => {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'format-option' + (opt.quality === state.quality ? ' selected' : '');
      btn.setAttribute('role', 'radio');
      btn.setAttribute('aria-checked', String(opt.quality === state.quality));

      const left = document.createElement('div');
      left.className = 'fmt-left';
      const radio = document.createElement('span');
      radio.className = 'fmt-radio';
      const label = document.createElement('span');
      label.className = 'fmt-label';
      label.textContent = opt.label;
      left.append(radio, label);

      const meta = document.createElement('div');
      meta.className = 'fmt-meta mono';
      if (opt.filesize > 0) {
        const sizeSpan = document.createElement('span');
        sizeSpan.textContent = formatBytes(opt.filesize);
        meta.appendChild(sizeSpan);
      }
      const badge = document.createElement('span');
      badge.className = 'fmt-badge';
      badge.textContent = opt.container;
      meta.appendChild(badge);

      btn.append(left, meta);
      btn.addEventListener('click', () => {
        state.quality = opt.quality;
        renderFormatOptions();
      });

      el.formatList.appendChild(btn);
    });
  }

  // Start Download
  el.downloadBtn.addEventListener('click', async () => {
    if (!state.media) return;
    el.downloadBtn.disabled = true;

    try {
      const res = await fetch('/api/downloads', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          url: state.media.webpage_url || el.urlInput.value.trim(),
          mode: state.mode,
          quality: state.quality,
          title: state.media.title,
          thumbnail: state.media.thumbnail,
        }),
      });
      const job = await res.json();
      if (!res.ok) {
        throw new Error(job.error || 'Gagal memulai unduhan.');
      }
      upsertJob(job);
      subscribeJob(job.id);
    } catch (err) {
      showError(err.message);
    } finally {
      el.downloadBtn.disabled = false;
    }
  });

  function upsertJob(job) {
    state.jobs.set(job.id, job);
    renderJobs();
  }

  function subscribeJob(jobID) {
    if (state.streams.has(jobID)) return;
    const es = new EventSource('/api/jobs/' + encodeURIComponent(jobID) + '/events');
    state.streams.set(jobID, es);

    es.addEventListener('progress', (evt) => {
      try {
        const job = JSON.parse(evt.data);
        upsertJob(job);
        if (job.status === 'completed') {
          es.close();
          state.streams.delete(jobID);
          if (!state.autoDownloaded.has(jobID)) {
            state.autoDownloaded.add(jobID);
            triggerBrowserDownload(jobID);
          }
        } else if (job.status === 'failed') {
          es.close();
          state.streams.delete(jobID);
        }
      } catch (_) {}
    });

    es.onerror = () => {
      es.close();
      state.streams.delete(jobID);
    };
  }

  function triggerBrowserDownload(jobID) {
    const a = document.createElement('a');
    a.href = '/api/jobs/' + encodeURIComponent(jobID) + '/file';
    a.style.display = 'none';
    document.body.appendChild(a);
    a.click();
    a.remove();
  }

  function renderJobs() {
    const list = Array.from(state.jobs.values()).sort(
      (a, b) => new Date(b.created_at) - new Date(a.created_at)
    );

    el.jobCount.textContent = list.length + ' item';
    el.emptyQueue.classList.toggle('hidden', list.length > 0);
    el.jobList.innerHTML = '';

    list.forEach((job) => {
      const row = document.createElement('article');
      row.className = 'card job-row';

      const top = document.createElement('div');
      top.className = 'job-top';

      const info = document.createElement('div');
      info.className = 'job-info';

      const title = document.createElement('div');
      title.className = 'job-title';
      title.textContent = job.title || job.url;

      const sub = document.createElement('div');
      sub.className = 'job-sub mono';
      const plat = document.createElement('span');
      plat.className = 'plat-pill';
      plat.textContent = (job.platform || '').toUpperCase();
      const spec = document.createElement('span');
      spec.textContent = (job.mode === 'audio' ? 'AUDIO' : 'VIDEO') + ' · ' + job.quality;
      sub.append(plat, spec);

      if (job.file_size > 0) {
        const sz = document.createElement('span');
        sz.textContent = formatBytes(job.file_size);
        sub.appendChild(sz);
      }

      info.append(title, sub);

      const actions = document.createElement('div');
      actions.className = 'job-actions';

      if (job.status === 'completed') {
        const saveLink = document.createElement('a');
        saveLink.className = 'btn-sm save';
        saveLink.href = '/api/jobs/' + encodeURIComponent(job.id) + '/file';
        saveLink.textContent = 'Simpan';
        actions.appendChild(saveLink);
      }

      const delBtn = document.createElement('button');
      delBtn.type = 'button';
      delBtn.className = 'btn-sm delete';
      delBtn.textContent = 'Hapus';
      delBtn.addEventListener('click', () => deleteJob(job.id));
      actions.appendChild(delBtn);

      top.append(info, actions);

      const track = document.createElement('div');
      track.className = 'progress-track';
      const fill = document.createElement('div');
      fill.className = 'progress-fill';
      if (job.status === 'completed') fill.classList.add('completed');
      if (job.status === 'failed') fill.classList.add('failed');
      fill.style.width = Math.min(100, Math.max(0, job.progress || 0)) + '%';
      track.appendChild(fill);

      const telemetry = document.createElement('div');
      telemetry.className = 'job-telemetry mono';

      const stage = document.createElement('span');
      stage.textContent = job.stage || job.status;

      const stats = document.createElement('span');
      if (job.status === 'completed') {
        stats.textContent = '100%';
      } else if (job.status === 'failed') {
        stats.textContent = 'Error';
      } else {
        const parts = [(job.progress || 0).toFixed(1) + '%'];
        if (job.speed) parts.push(job.speed);
        if (job.eta) parts.push('ETA ' + job.eta);
        stats.textContent = parts.join(' · ');
      }
      telemetry.append(stage, stats);

      row.append(top, track, telemetry);

      if (job.error) {
        const errDiv = document.createElement('div');
        errDiv.className = 'job-error';
        errDiv.textContent = job.error;
        row.appendChild(errDiv);
      }

      el.jobList.appendChild(row);
    });
  }

  async function deleteJob(jobID) {
    if (state.streams.has(jobID)) {
      state.streams.get(jobID).close();
      state.streams.delete(jobID);
    }
    try {
      await fetch('/api/jobs/' + encodeURIComponent(jobID), { method: 'DELETE' });
    } catch (_) {}
    state.jobs.delete(jobID);
    renderJobs();
  }

  async function loadHealth() {
    try {
      const res = await fetch('/api/health');
      const data = await res.json();
      if (data.status === 'ok') {
        el.engineDot.className = 'status-dot ok';
        el.engineLabel.textContent = 'yt-dlp ' + (data.yt_dlp || 'ready');
      } else {
        el.engineDot.className = 'status-dot err';
        el.engineLabel.textContent = 'engine terbatas';
      }
    } catch (_) {
      el.engineDot.className = 'status-dot err';
      el.engineLabel.textContent = 'offline';
    }
  }

  async function loadExistingJobs() {
    try {
      const res = await fetch('/api/jobs');
      const data = await res.json();
      (data.jobs || []).forEach((job) => {
        state.jobs.set(job.id, job);
        if (job.status === 'queued' || job.status === 'downloading' || job.status === 'processing') {
          subscribeJob(job.id);
        }
      });
      renderJobs();
    } catch (_) {}
  }

  function formatBytes(bytes) {
    if (!bytes || bytes <= 0) return '';
    const units = ['B', 'KB', 'MB', 'GB'];
    let val = bytes;
    let i = 0;
    while (val >= 1024 && i < units.length - 1) {
      val /= 1024;
      i++;
    }
    return val.toFixed(i === 0 ? 0 : 1) + ' ' + units[i];
  }

  loadHealth();
  loadExistingJobs();
  syncInputUI();
})();
