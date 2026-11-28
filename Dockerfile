FROM golang:1.23-alpine AS builder

WORKDIR /src
COPY go.mod ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/serba-download ./cmd/server

FROM alpine:3.21

RUN apk add --no-cache \
    ca-certificates \
    curl \
    ffmpeg \
    nodejs \
    python3 \
    tzdata \
    && curl -fsSL https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp -o /usr/local/bin/yt-dlp \
    && chmod a+rx /usr/local/bin/yt-dlp \
    && addgroup -S serba \
    && adduser -S -G serba serba \
    && mkdir -p /data/downloads /data/.cache \
    && chown -R serba:serba /data \
    && printf '%s\n' \
        '--js-runtimes node:/usr/bin/node' \
        '--remote-components ejs:github' \
        '--force-ipv4' \
        '--socket-timeout 15' \
        '--cache-dir /data/.cache' \
        > /etc/yt-dlp.conf

COPY --from=builder /out/serba-download /usr/local/bin/serba-download

USER serba
WORKDIR /data

ENV PORT=7000 \
    DOWNLOAD_DIR=/data/downloads \
    XDG_CACHE_HOME=/data/.cache \
    FILE_TTL=30m \
    MAX_CONCURRENT=3

EXPOSE 7000

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:7000/api/health || exit 1

ENTRYPOINT ["/usr/local/bin/serba-download"]
