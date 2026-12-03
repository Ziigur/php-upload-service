// upload-service: a small file upload service. POST a multipart field "file"
// to /upload.php and get back a JSON {"url": ...} pointing to the stored file.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}
	store, err := NewStorage(cfg.UploadDir, cfg.MaxStorage)
	if err != nil {
		logger.Error("cannot open upload directory", "dir", cfg.UploadDir, "err", err)
		os.Exit(1)
	}

	exts := make([]string, 0, len(cfg.AllowedExts))
	for e := range cfg.AllowedExts {
		exts = append(exts, e)
	}
	slices.Sort(exts)
	logger.Info("starting upload-service",
		"listen", cfg.ListenAddr,
		"public_base_url", cfg.PublicBaseURL,
		"upload_dir", cfg.UploadDir,
		"max_storage", cfg.MaxStorage,
		"max_file_size", cfg.MaxFileSize,
		"used_bytes", store.Used(),
		"allowed_extensions", strings.Join(exts, ","),
		"auth_required", cfg.UploadToken != "",
	)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           NewServer(cfg, store, logger).Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute, // large uploads over slow links
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 * 1024,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server failed", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "err", err)
		}
	}
}
