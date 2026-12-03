package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Old PHP names were uniqid() (13 hex chars) + the original extension, which
// could be upper case. New names are 32 hex chars + a lower case extension.
var storedNameRe = regexp.MustCompile(`^[A-Za-z0-9]{1,64}\.[A-Za-z0-9]{1,10}$`)

// Content types are decided here, never by sniffing the file.
var contentTypes = map[string]string{
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"png":  "image/png",
	"gif":  "image/gif",
	"webp": "image/webp",
	"avif": "image/avif",
	"pdf":  "application/pdf",
	"mp3":  "audio/mpeg",
	"wav":  "audio/wav",
	"ogg":  "audio/ogg",
	"mp4":  "video/mp4",
	"webm": "video/webm",
	"txt":  "text/plain; charset=utf-8",
	"csv":  "text/csv; charset=utf-8",
	"json": "application/json",
	"zip":  "application/zip",
}

type Server struct {
	cfg   *Config
	store *Storage
	log   *slog.Logger
}

func NewServer(cfg *Config, store *Storage, log *slog.Logger) *Server {
	return &Server{cfg: cfg, store: store, log: log}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", s.handleIndex)
	mux.HandleFunc("/index.php", s.handleIndex)
	mux.HandleFunc("/upload.php", s.handleUpload)
	mux.HandleFunc("/upload", s.handleUpload)
	mux.HandleFunc("GET /uploads/{name}", s.handleFile)
	return s.logRequests(mux)
}

type action struct {
	Action string `json:"action"`
	URL    string `json:"url"`
	Method string `json:"method"`
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string][]action{
		"actions": {{Action: "upload", URL: s.cfg.PublicBaseURL + "/upload.php", Method: "POST"}},
	})
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		h.Set("Allow", "POST, OPTIONS")
		writeText(w, http.StatusMethodNotAllowed, "Use POST to upload files")
		return
	}
	if s.cfg.UploadToken != "" && !s.validToken(r) {
		writeText(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	// Leave some room for multipart headers and other form fields.
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxFileSize+1024*1024)

	mr, err := r.MultipartReader()
	if err != nil {
		writeText(w, http.StatusBadRequest, "No file uploaded")
		return
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				writeText(w, http.StatusRequestEntityTooLarge, "File too large")
			} else {
				writeText(w, http.StatusBadRequest, "No file uploaded")
			}
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			part.Close()
			continue
		}

		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(part.FileName()), "."))
		if !extRe.MatchString(ext) || !s.cfg.AllowedExts[ext] {
			part.Close()
			writeText(w, http.StatusUnsupportedMediaType, "File type not allowed")
			return
		}

		name, err := s.store.Save(part, ext, s.cfg.MaxFileSize)
		part.Close()
		if err != nil {
			var mbe *http.MaxBytesError
			switch {
			case errors.Is(err, ErrFileTooLarge), errors.As(err, &mbe):
				writeText(w, http.StatusRequestEntityTooLarge, "File too large")
			case errors.Is(err, ErrStorageFull):
				writeText(w, http.StatusInternalServerError, "Storage limit reached")
			default:
				s.log.Error("saving upload failed", "err", err)
				writeText(w, http.StatusInternalServerError, "Failed to upload file")
			}
			return
		}

		s.log.Info("file uploaded", "name", name, "used_bytes", s.store.Used())
		writeJSON(w, http.StatusOK, map[string]string{
			"url": s.cfg.PublicBaseURL + "/uploads/" + url.PathEscape(name),
		})
		return
	}
}

func (s *Server) validToken(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	// Hash both so the comparison does not leak the token length.
	a := sha256.Sum256([]byte(strings.TrimSpace(got)))
	b := sha256.Sum256([]byte(s.cfg.UploadToken))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !storedNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(name[strings.LastIndexByte(name, '.')+1:])
	if !s.cfg.AllowedExts[ext] {
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(filepath.Join(s.store.dir, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	h := w.Header()
	if ct, ok := contentTypes[ext]; ok {
		h.Set("Content-Type", ct)
	} else {
		// Extension added to ALLOWED_EXTENSIONS without a known type: force download.
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", "attachment")
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Access-Control-Allow-Origin", "*")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func writeText(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	w.Write([]byte(msg + "\n"))
}

// writeJSON mimics PHP's json_encode(JSON_UNESCAPED_SLASHES | JSON_PRETTY_PRINT) . "\n".
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "    ")
	enc.Encode(v)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		s.log.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"bytes_in", r.ContentLength,
			"bytes_out", rec.bytes,
			"remote", r.RemoteAddr,
			"forwarded_for", r.Header.Get("X-Forwarded-For"),
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}
