package platform

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// Platform represents a supported social media / video platform.
type Platform string

const (
	YouTube   Platform = "youtube"
	Instagram Platform = "instagram"
	TikTok    Platform = "tiktok"
	Threads   Platform = "threads"
)

var (
	ErrEmptyURL           = errors.New("URL tidak boleh kosong")
	ErrInvalidURL         = errors.New("format URL tidak valid")
	ErrUnsupportedScheme  = errors.New("hanya URL http:// atau https:// yang didukung")
	ErrUnsupportedDomain  = errors.New("platform belum didukung (hanya YouTube, Instagram, TikTok, dan Threads)")
)

// Detect validates a raw URL and identifies its supported platform.
func Detect(rawURL string) (Platform, string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", "", ErrEmptyURL
	}

	// Reject flag-like inputs and any whitespace/control characters.
	if strings.HasPrefix(trimmed, "-") {
		return "", "", ErrInvalidURL
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", "", ErrInvalidURL
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", "", ErrInvalidURL
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", ErrUnsupportedScheme
	}

	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", "", ErrInvalidURL
	}

	host = stripSubdomainPrefixes(host)

	switch {
	case isYouTubeHost(host):
		return YouTube, normalizeYouTubeURL(parsed), nil
	case isInstagramHost(host):
		return Instagram, parsed.String(), nil
	case isTikTokHost(host):
		return TikTok, parsed.String(), nil
	case isThreadsHost(host):
		return Threads, parsed.String(), nil
	default:
		return "", "", fmt.Errorf("%w: %s", ErrUnsupportedDomain, host)
	}
}

func normalizeYouTubeURL(u *url.URL) string {
	copyURL := *u
	q := copyURL.Query()
	if q.Get("v") != "" {
		q.Del("list")
		q.Del("index")
		q.Del("start_radio")
		q.Del("pp")
		copyURL.RawQuery = q.Encode()
	}
	return copyURL.String()
}

// ExtractYouTubeID returns the 11-char (or general) YouTube video ID if present.
func ExtractYouTubeID(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	host := stripSubdomainPrefixes(strings.ToLower(u.Hostname()))
	if !isYouTubeHost(host) {
		return ""
	}
	if host == "youtu.be" {
		id := strings.Trim(u.Path, "/")
		if i := strings.IndexByte(id, '/'); i >= 0 {
			id = id[:i]
		}
		return id
	}
	if v := u.Query().Get("v"); v != "" {
		return v
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live") {
		return parts[1]
	}
	return ""
}

func stripSubdomainPrefixes(host string) string {
	for _, prefix := range []string{"www.", "m.", "mobile."} {
		if strings.HasPrefix(host, prefix) {
			return strings.TrimPrefix(host, prefix)
		}
	}
	return host
}

func isYouTubeHost(host string) bool {
	return host == "youtube.com" ||
		host == "youtu.be" ||
		host == "music.youtube.com" ||
		host == "youtube-nocookie.com"
}

func isInstagramHost(host string) bool {
	return host == "instagram.com" || host == "instagr.am"
}

func isTikTokHost(host string) bool {
	return host == "tiktok.com" ||
		host == "vm.tiktok.com" ||
		host == "vt.tiktok.com"
}

func isThreadsHost(host string) bool {
	return host == "threads.net" || host == "threads.com"
}
