package main

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	defaultUploadDir   = "/var/lib/upload-service/uploads"
	defaultMaxStorage  = 100 * 1024 * 1024 // 100 MB, same default as the PHP version
	defaultMaxFileSize = 25 * 1024 * 1024  // 25 MB
	defaultAllowedExts = "jpg,jpeg,png,gif,webp,avif,pdf,mp3,wav,ogg,mp4,webm,txt,csv,json,zip"
)

var extRe = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

type Config struct {
	ListenAddr    string
	UploadDir     string
	PublicBaseURL string // e.g. "https://upload.example.com", no trailing slash
	MaxStorage    int64
	MaxFileSize   int64
	AllowedExts   map[string]bool
	UploadToken   string // empty = no authentication required
}

// LoadConfig reads configuration from environment variables via getenv.
func LoadConfig(getenv func(string) string) (*Config, error) {
	cfg := &Config{
		ListenAddr:  getenv("LISTEN_ADDR"),
		UploadDir:   getenv("UPLOAD_DIR"),
		UploadToken: strings.TrimSpace(getenv("UPLOAD_TOKEN")),
	}

	if cfg.ListenAddr == "" {
		port := getenv("APP_PORT")
		if port == "" {
			port = "8080"
		}
		cfg.ListenAddr = "127.0.0.1:" + port
	}
	if cfg.UploadDir == "" {
		cfg.UploadDir = defaultUploadDir
	}

	base := strings.TrimRight(strings.TrimSpace(getenv("PUBLIC_BASE_URL")), "/")
	if base == "" {
		return nil, fmt.Errorf("PUBLIC_BASE_URL is required (e.g. https://upload.example.com)")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("PUBLIC_BASE_URL must be an absolute http(s) URL, got %q", base)
	}
	cfg.PublicBaseURL = base

	if cfg.MaxStorage, err = parseSize(getenv("MAX_STORAGE"), defaultMaxStorage); err != nil {
		return nil, fmt.Errorf("MAX_STORAGE: %w", err)
	}
	if cfg.MaxFileSize, err = parseSize(getenv("MAX_FILE_SIZE"), defaultMaxFileSize); err != nil {
		return nil, fmt.Errorf("MAX_FILE_SIZE: %w", err)
	}

	exts := getenv("ALLOWED_EXTENSIONS")
	if strings.TrimSpace(exts) == "" {
		exts = defaultAllowedExts
	}
	cfg.AllowedExts = map[string]bool{}
	for _, e := range strings.Split(exts, ",") {
		e = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		if e == "" {
			continue
		}
		if !extRe.MatchString(e) {
			return nil, fmt.Errorf("ALLOWED_EXTENSIONS: invalid extension %q", e)
		}
		cfg.AllowedExts[e] = true
	}
	if len(cfg.AllowedExts) == 0 {
		return nil, fmt.Errorf("ALLOWED_EXTENSIONS must contain at least one extension")
	}

	return cfg, nil
}

func parseSize(s string, def int64) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("must be a positive number of bytes, got %q", s)
	}
	return n, nil
}
