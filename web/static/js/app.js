(function () {
  'use strict';

  const state = {
    media: null,
    mode: 'video',
    quality: 'best',
    jobs: new Map(),
    streams: new Map(),
    pollers: new Map(),
    autoDownloaded: new Set(),
    activeInspectorJobID: null,
    lastAnalyzedURL: '',
    inspectController: null,
    formatsController: null,
    debounceTimer: null,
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
    inspectLoading: document.getElementById('inspectLoading'),
    inspectLoadingText: document.getElementById('inspectLoadingText'),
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
    inlineDownload: document.getElementById('inlineDownload'),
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
      if (u.protocol !== 'http:' && u.protocol !== 'https:') return null;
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
    return detected;
  }

  function scheduleAutoAnalyze(delayMs) {
    clearTimeout(state.debounceTimer);
    state.debounceTimer = setTimeout(() => {
      const val = el.urlInput.value.trim();
      const plat = detectClientPlatform(val);
      if (plat && val !== state.lastAnalyzedURL) {
        analyzeURL(val, plat);
      }
    }, delayMs);
  }

  el.urlInput.addEventListener('input', () => {
    hideError();
    const plat = syncInputUI();
    if (plat) {
      scheduleAutoAnalyze(350);
    }
  });

  el.urlInput.addEventListener('paste', () => {
    setTimeout(() => {
      hideError();
      const plat = syncInputUI();
      if (plat) {
        scheduleAutoAnalyze(80);
      }
    }, 10);
  });

  el.pasteBtn.addEventListener('click', async () => {
    try {
      const text = await navigator.clipboard.readText();
      if (text) {
        el.urlInput.value = text.trim();
        const plat = syncInputUI();
        el.urlInput.focus();
        if (plat) {
          analyzeURL(el.urlInput.value.trim(), plat);
        }
      }
    } catch (_) {
      el.urlInput.focus();
    }
  });

  el.clearBtn.addEventListener('click', resetInspector);

  function resetInspector() {
    clearTimeout(state.debounceTimer);
    if (state.inspectController) {
      state.inspectController.abort();
      state.inspectController = null;
    }
    if (state.formatsController) {
      state.formatsController.abort();
      state.formatsController = null;
    }
    el.urlInput.value = '';
    state.media = null;
    state.lastAnalyzedURL = '';
    state.activeInspectorJobID = null;
    el.inspectorCard.classList.add('hidden');
    el.inspectLoading.classList.add('hidden');
    el.inlineDownload.classList.add('hidden');
    el.inlineDownload.innerHTML = '';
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

  // Analyze URL on form submit
  el.inspectForm.addEventListener('submit', (e) => {
    e.preventDefault();
    const url = el.urlInput.value.trim();
    if (!url) {
      showError('Masukkan tautan YouTube, Instagram, TikTok, atau Threads terlebih dahulu.');
      return;
    }
    analyzeURL(url, detectClientPlatform(url));
  });

  async function analyzeURL(url, platHint) {
    clearTimeout(state.debounceTimer);
    if (state.inspectController) {
      state.inspectController.abort();
    }
    state.inspectController = new AbortController();
    state.lastAnalyzedURL = url;

    setAnalyzing(true, platHint);
    hideError();

    try {
      const res = await fetch('/api/info', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url }),
        signal: state.inspectController.signal,
      });
      const data = await res.json();
      if (!res.ok) {
        throw new Error(data.error || 'Gagal menganalisis tautan.');
      }
      renderMediaInspector(data);
    } catch (err) {
      if (err.name === 'AbortError') return;
      state.lastAnalyzedURL = '';
      showError(err.message);
      el.inspectorCard.classList.add('hidden');
    } finally {
      setAnalyzing(false);
    }
  }

  function setAnalyzing(loading, platHint) {
    el.analyzeBtn.disabled = loading;
    el.analyzeSpinner.classList.toggle('hidden', !loading);
    el.analyzeBtn.querySelector('.btn-label').textContent = loading ? 'Menganalisis...' : 'Analisis';
    if (loading) {
      const platName = platHint ? platHint.toUpperCase() : 'media';
      el.inspectLoadingText.textContent = 'Mengambil informasi dari ' + platName + '...';
      el.inspectLoading.classList.remove('hidden');
    } else {
      el.inspectLoading.classList.add('hidden');
    }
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
    state.activeInspectorJobID = null;
    el.inlineDownload.classList.add('hidden');
    el.inlineDownload.innerHTML = '';

    el.mediaTitle.textContent = info.title || 'Media';
    el.mediaPlatform.textContent = (info.platform || '').toUpperCase();
    el.mediaUploader.textContent = info.uploader || '';
    if (info.duration && info.duration > 0) {
      el.mediaDuration.textContent = info.duration_text || '0:00';
      el.mediaDuration.classList.remove('hidden');
    } else {
      el.mediaDuration.classList.add('hidden');
    }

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

    if (info.formats_loading) {
      hydrateFormats(info.webpage_url || el.urlInput.value.trim());
    }
  }

  async function hydrateFormats(targetURL) {
    if (state.formatsController) {
      state.formatsController.abort();
    }
    state.formatsController = new AbortController();
    try {
      const res = await fetch('/api/formats', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url: targetURL }),
        signal: state.formatsController.signal,
      });
      if (!res.ok) return;
      const data = await res.json();
      if (!state.media) return;

      state.media.formats_loading = false;
      if (data.duration && data.duration > 0) {
        state.media.duration = data.duration;
        state.media.duration_text = data.duration_text;
        el.mediaDuration.textContent = data.duration_text;
        el.mediaDuration.classList.remove('hidden');
      }
      if (Array.isArray(data.video_formats) && data.video_formats.length > 0) {
        state.media.video_formats = data.video_formats;
        if (state.mode === 'video' && !data.video_formats.some((f) => f.quality === state.quality)) {
          state.quality = 'best';
        }
      }
      if (Array.isArray(data.audio_formats) && data.audio_formats.length > 0) {
        state.media.audio_formats = data.audio_formats;
      }
      renderFormatOptions();
    } catch (_) {
      if (state.media) {
        state.media.formats_loading = false;
        renderFormatOptions();
      }
    }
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
      } else if (state.media.formats_loading) {
        const loadingSpan = document.createElement('span');
        loadingSpan.textContent = 'menghitung...';
        meta.appendChild(loadingSpan);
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

  // Start Direct Browser Client Download
  el.downloadBtn.addEventListener('click', () => {
    if (!state.media) return;

    const mediaURL = state.media.webpage_url || el.urlInput.value.trim();
    const title = state.media.title || 'serba-download';
    const ext = state.mode === 'audio' ? (state.quality === 'm4a' ? '.m4a' : '.mp3') : '.mp4';
    const cleanFilename = sanitizeClientFilename(title, ext);
    const streamURL = buildStreamURL(mediaURL, state.mode, state.quality, title, cleanFilename);

    // Trigger native browser download synchronously on user click
    const a = document.createElement('a');
    a.href = streamURL;
    a.download = cleanFilename;
    a.style.display = 'none';
    document.body.appendChild(a);
    a.click();
    a.remove();

    const btnLabel = el.downloadBtn.querySelector('.btn-label');
    if (btnLabel) {
      btnLabel.textContent = 'Menyiapkan unduhan...';
      setTimeout(() => {
        btnLabel.textContent = 'Mulai Unduh';
      }, 1500);
    }

    showInlineDirectDownload(cleanFilename, streamURL);
    recordClientHistory({
      id: 'client-' + Date.now(),
      platform: state.media.platform,
      title: title,
      mode: state.mode,
      quality: state.quality,
      filename: cleanFilename,
      streamURL: streamURL,
      created_at: new Date().toISOString(),
      direct: true,
    });
  });

  function sanitizeClientFilename(title, ext) {
    const cleaned = (title || 'serba-download')
      .replace(/[\/\\:*?"<>|]/g, ' ')
      .replace(/\s+/g, ' ')
      .replace(/^[.\s]+|[.\s]+$/g, '')
      .slice(0, 120)
      .trim();
    return (cleaned || 'serba-download') + ext;
  }

  function buildStreamURL(url, mode, quality, title, cleanFilename) {
    const params = new URLSearchParams({
      url: url,
      mode: mode,
      quality: quality,
      title: title || '',
    });
    return '/api/stream/' + encodeURIComponent(cleanFilename) + '?' + params.toString();
  }

  function showInlineDirectDownload(filename, streamURL) {
    el.inlineDownload.classList.remove('hidden');
    el.inlineDownload.innerHTML = '';

    const head = document.createElement('div');
    head.className = 'inline-dl-head mono';
    const stage = document.createElement('span');
    stage.textContent = 'Mengunduh langsung di browser...';
    const badge = document.createElement('span');
    badge.textContent = 'DIRECT';
    head.append(stage, badge);

    const actions = document.createElement('div');
    actions.className = 'inline-dl-actions';
    const name = document.createElement('span');
    name.className = 'uploader-text mono';
    name.textContent = filename;
    const link = document.createElement('a');
    link.className = 'btn-sm save';
    link.href = streamURL;
    link.download = filename;
    link.textContent = 'Unduh Ulang';
    actions.append(name, link);

    el.inlineDownload.append(head, actions);
  }

  function recordClientHistory(entry) {
    state.jobs.set(entry.id, entry);
    renderJobs();
  }

  function upsertJob(job) {
    state.jobs.set(job.id, job);
    renderJobs();
    if (job.id === state.activeInspectorJobID) {
      renderInlineDownload(job);
    }
    if (job.status === 'completed') {
      stopWatchingJob(job.id);
      if (!state.autoDownloaded.has(job.id)) {
        state.autoDownloaded.add(job.id);
        triggerBrowserDownload(job.id);
      }
    } else if (job.status === 'failed') {
      stopWatchingJob(job.id);
    }
  }

  function watchJob(jobID) {
    if (!state.streams.has(jobID)) {
      const es = new EventSource('/api/jobs/' + encodeURIComponent(jobID) + '/events');
      state.streams.set(jobID, es);

      es.addEventListener('progress', (evt) => {
        try {
          const job = JSON.parse(evt.data);
          upsertJob(job);
        } catch (_) {}
      });

      es.onerror = () => {
        es.close();
        state.streams.delete(jobID);
      };
    }

    // Reliable polling fallback in case SSE is buffered by a reverse proxy
    if (!state.pollers.has(jobID)) {
      const timer = setInterval(async () => {
        try {
          const res = await fetch('/api/jobs/' + encodeURIComponent(jobID));
          if (!res.ok) {
            if (res.status === 404) stopWatchingJob(jobID);
            return;
          }
          const job = await res.json();
          upsertJob(job);
        } catch (_) {}
      }, 1200);
      state.pollers.set(jobID, timer);
    }
  }

  function stopWatchingJob(jobID) {
    if (state.streams.has(jobID)) {
      state.streams.get(jobID).close();
      state.streams.delete(jobID);
    }
    if (state.pollers.has(jobID)) {
      clearInterval(state.pollers.get(jobID));
      state.pollers.delete(jobID);
    }
  }

  function triggerBrowserDownload(jobID) {
    const iframe = document.createElement('iframe');
    iframe.style.display = 'none';
    iframe.src = '/api/jobs/' + encodeURIComponent(jobID) + '/file';
    document.body.appendChild(iframe);
    setTimeout(() => iframe.remove(), 60000);
  }

  function renderInlineDownload(job) {
    el.inlineDownload.classList.remove('hidden');
    el.inlineDownload.innerHTML = '';

    const head = document.createElement('div');
    head.className = 'inline-dl-head mono';
    const stage = document.createElement('span');
    stage.textContent = job.stage || job.status;
    const pct = document.createElement('span');
    if (job.status === 'completed') {
      pct.textContent = '100%' + (job.file_size > 0 ? ' · ' + formatBytes(job.file_size) : '');
    } else if (job.status === 'failed') {
      pct.textContent = 'Gagal';
    } else {
      const parts = [(job.progress || 0).toFixed(1) + '%'];
      if (job.speed) parts.push(job.speed);
      if (job.eta) parts.push('ETA ' + job.eta);
      pct.textContent = parts.join(' · ');
    }
    head.append(stage, pct);

    const track = document.createElement('div');
    track.className = 'progress-track';
    const fill = document.createElement('div');
    fill.className = 'progress-fill';
    if (job.status === 'completed') fill.classList.add('completed');
    if (job.status === 'failed') fill.classList.add('failed');
    fill.style.width = Math.min(100, Math.max(0, job.progress || 0)) + '%';
    track.appendChild(fill);

    el.inlineDownload.append(head, track);

    if (job.status === 'completed') {
      const actions = document.createElement('div');
      actions.className = 'inline-dl-actions';
      const name = document.createElement('span');
      name.className = 'uploader-text mono';
      name.textContent = job.filename || 'File siap';
      const saveLink = document.createElement('a');
      saveLink.className = 'btn-sm save';
      saveLink.href = '/api/jobs/' + encodeURIComponent(job.id) + '/file';
      saveLink.textContent = 'Simpan File';
      actions.append(name, saveLink);
      el.inlineDownload.appendChild(actions);
    } else if (job.error) {
      const errDiv = document.createElement('div');
      errDiv.className = 'job-error';
      errDiv.textContent = job.error;
      el.inlineDownload.appendChild(errDiv);
    }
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

      if (job.direct) {
        const saveLink = document.createElement('a');
        saveLink.className = 'btn-sm save';
        saveLink.href = job.streamURL;
        saveLink.download = job.filename || 'download';
        saveLink.textContent = 'Unduh Lagi';
        actions.appendChild(saveLink);
      } else if (job.status === 'completed') {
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

      if (job.direct) {
        const telemetry = document.createElement('div');
        telemetry.className = 'job-telemetry mono';
        const stage = document.createElement('span');
        stage.textContent = job.filename || 'Direct stream';
        const stats = document.createElement('span');
        stats.textContent = 'Dikirim ke browser';
        telemetry.append(stage, stats);
        row.append(top, telemetry);
        el.jobList.appendChild(row);
        return;
      }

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
    stopWatchingJob(jobID);
    try {
      await fetch('/api/jobs/' + encodeURIComponent(jobID), { method: 'DELETE' });
    } catch (_) {}
    state.jobs.delete(jobID);
    if (state.activeInspectorJobID === jobID) {
      state.activeInspectorJobID = null;
      el.inlineDownload.classList.add('hidden');
    }
    renderJobs();
  }

  async function loadHealth() {
    try {
      const res = await fetch('/api/health');
      const data = await res.json();
      if (data.status === 'ok') {
        el.engineDot.className = 'status-dot ok';
        el.engineLabel.textContent = 'yt-dlp ' + (data.yt_dlp || 'ready') + (data.version ? ' · v' + data.version : '');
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
          watchJob(job.id);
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
