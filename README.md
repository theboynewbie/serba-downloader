# Serba Download

Aplikasi web self-hosted berbahasa **Go** penuh untuk mengunduh video dan audio dari **YouTube**, **Instagram**, **TikTok**, dan **Threads**. Dirancang dengan antarmuka bersih, cepat, responsif (Light & Dark mode), pembaruan progres real-time via Server-Sent Events (SSE), serta siap di-deploy di **Portainer** maupun Docker Compose.

## Fitur Utama

- **Multi-Platform**: Mendukung tautan YouTube (`youtube.com`, `youtu.be`, Shorts), Instagram (Reels, Post), TikTok (`tiktok.com`, `vm.tiktok.com`, `vt.tiktok.com`), dan Threads (`threads.net`, `threads.com`).
- **Full Go Backend**: Zero external Go dependencies (100% Go standard library), embedded web assets (`go:embed`), single static binary.
- **Inspeksi Media & Pilih Kualitas**: Pratinjau thumbnail (melalui proxy SSRF-safe), durasi, judul, pembuat konten, serta pilihan kualitas Video+Audio (`MP4` 4K/2K/1080p/720p/480p/360p) atau Audio Saja (`MP3 320kbps`, `MP3 192kbps`, `M4A Original`).
- **Progres Real-Time (SSE)**: Pantau persentase unduhan, kecepatan, ETA, dan tahap penggabungan secara langsung tanpa polling.
- **Pembersihan Otomatis**: File hasil unduhan otomatis dihapus setelah `FILE_TTL` (default `30m`) agar penyimpanan container tetap hemat.

---

## Deploy di Portainer

### Opsi 1: Portainer Stack via Git Repository (Direkomendasikan)

1. Buka **Portainer** → pilih Environment → **Stacks** → **+ Add stack**.
2. Isi **Name**: `serba-download`.
3. Pada **Build method**, pilih **Repository**.
4. Isi detail repository:
   - **Repository URL**: `https://github.com/theboynewbie/serba-downloader.git`
   - **Repository reference**: `refs/heads/main`
   - **Compose path**: `docker-compose.yml`
5. *(Opsional)* Sesuaikan environment variables jika diperlukan (misalnya `MAX_CONCURRENT`, `FILE_TTL`).
6. Klik **Deploy the stack**.
7. Setelah container berstatus `healthy`, buka browser ke `http://<IP-SERVER>:8080`.

### Opsi 2: Portainer Web Editor

1. Buka **Portainer** → **Stacks** → **+ Add stack** → pilih **Web editor**.
2. Salin isi [`docker-compose.yml`](docker-compose.yml) (atau gunakan image yang sudah di-build).
3. Klik **Deploy the stack**.

---

## Konfigurasi Environment Variables

| Variable | Default | Keterangan |
| --- | --- | --- |
| `PORT` | `8080` | Port HTTP server |
| `DOWNLOAD_DIR` | `/data/downloads` | Direktori penyimpanan sementara |
| `FILE_TTL` | `30m` | Durasi retensi file sebelum dihapus otomatis |
| `MAX_CONCURRENT` | `3` | Jumlah maksimal unduhan berjalan bersamaan |
| `COOKIES_FILE` | *(kosong)* | Path ke file `cookies.txt` (format Netscape) untuk konten privat/terbatas |
| `YT_DLP_PATH` | `yt-dlp` | Path binary `yt-dlp` |
| `FFMPEG_PATH` | `ffmpeg` | Path binary `ffmpeg` |

### Menggunakan `cookies.txt` (Opsional)

Jika Instagram, Threads, atau YouTube membatasi akses (misalnya konten butuh login atau rate-limit IP server):
1. Ekspor cookies browser ke file `cookies.txt` (format Netscape).
2. Mount file tersebut ke container pada `/data/cookies.txt:ro` dan aktifkan `COOKIES_FILE=/data/cookies.txt` di `docker-compose.yml`.

---

## Pengembangan Lokal

Prasyarat: **Go 1.23+**, **yt-dlp**, dan **ffmpeg** tersedia di `PATH`.

```bash
# Jalankan unit test
go test -v ./...

# Jalankan server secara lokal
go run ./cmd/server
```

Buka `http://localhost:8080`.
