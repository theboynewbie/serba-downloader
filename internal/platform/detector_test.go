package platform

import (
	"errors"
	"testing"
)

func TestDetect(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantPlat Platform
		wantErr  error
	}{
		{
			name:     "youtube watch",
			input:    "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
			wantPlat: YouTube,
		},
		{
			name:     "youtube shorts",
			input:    "https://youtube.com/shorts/abc123XYZ",
			wantPlat: YouTube,
		},
		{
			name:     "youtube short link",
			input:    "https://youtu.be/dQw4w9WgXcQ?si=test",
			wantPlat: YouTube,
		},
		{
			name:     "youtube music",
			input:    "https://music.youtube.com/watch?v=dQw4w9WgXcQ",
			wantPlat: YouTube,
		},
		{
			name:     "instagram reel",
			input:    "https://www.instagram.com/reel/C1234567890/",
			wantPlat: Instagram,
		},
		{
			name:     "instagram post",
			input:    "https://instagram.com/p/C1234567890/?igsh=abc",
			wantPlat: Instagram,
		},
		{
			name:     "tiktok standard",
			input:    "https://www.tiktok.com/@user/video/7123456789012345678",
			wantPlat: TikTok,
		},
		{
			name:     "tiktok vm short",
			input:    "https://vm.tiktok.com/ZM1234567/",
			wantPlat: TikTok,
		},
		{
			name:     "tiktok vt short",
			input:    "https://vt.tiktok.com/ZS1234567/",
			wantPlat: TikTok,
		},
		{
			name:     "threads net",
			input:    "https://www.threads.net/@zuck/post/C1234567890",
			wantPlat: Threads,
		},
		{
			name:     "threads com",
			input:    "https://threads.com/@zuck/post/C1234567890",
			wantPlat: Threads,
		},
		{
			name:    "empty url",
			input:   "   ",
			wantErr: ErrEmptyURL,
		},
		{
			name:    "file scheme rejected",
			input:   "file:///etc/passwd",
			wantErr: ErrUnsupportedScheme,
		},
		{
			name:    "javascript scheme rejected",
			input:   "javascript:alert(1)",
			wantErr: ErrUnsupportedScheme,
		},
		{
			name:    "flag injection rejected",
			input:   "--exec=whoami",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "whitespace inside url rejected",
			input:   "https://youtube.com/watch?v=123 --help",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "unsupported domain",
			input:   "https://vimeo.com/123456",
			wantErr: ErrUnsupportedDomain,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plat, normalized, err := Detect(tc.input)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected error %v, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if plat != tc.wantPlat {
				t.Fatalf("expected platform %q, got %q", tc.wantPlat, plat)
			}
			if normalized == "" {
				t.Fatal("expected non-empty normalized URL")
			}
		})
	}
}

func TestNormalizeYouTubeAndExtractID(t *testing.T) {
	plat, norm, err := Detect("https://www.youtube.com/watch?v=B0dHBemiP4E&list=RDB0dHBemiP4E&start_radio=1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plat != YouTube {
		t.Fatalf("expected youtube, got %s", plat)
	}
	if norm != "https://www.youtube.com/watch?v=B0dHBemiP4E" {
		t.Fatalf("expected playlist params stripped, got %q", norm)
	}

	idCases := []struct {
		url  string
		want string
	}{
		{"https://www.youtube.com/watch?v=B0dHBemiP4E", "B0dHBemiP4E"},
		{"https://youtu.be/dQw4w9WgXcQ?si=abc", "dQw4w9WgXcQ"},
		{"https://youtube.com/shorts/xyz123", "xyz123"},
		{"https://instagram.com/reel/abc", ""},
	}
	for _, tc := range idCases {
		if got := ExtractYouTubeID(tc.url); got != tc.want {
			t.Fatalf("ExtractYouTubeID(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}
