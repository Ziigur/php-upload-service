package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type testEnv struct {
	cfg *Config
	srv *httptest.Server
	dir string
}

func newTestEnv(t *testing.T, env map[string]string) *testEnv {
	t.Helper()
	dir := t.TempDir()
	vals := map[string]string{
		"PUBLIC_BASE_URL": "https://upload.example.com",
		"UPLOAD_DIR":      dir,
	}
	for k, v := range env {
		vals[k] = v
	}
	cfg, err := LoadConfig(func(k string) string { return vals[k] })
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStorage(cfg.UploadDir, cfg.MaxStorage)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(NewServer(cfg, store, logger).Routes())
	t.Cleanup(srv.Close)
	return &testEnv{cfg: cfg, srv: srv, dir: dir}
}

func multipartBody(t *testing.T, field, filename string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if field != "" {
		fw, err := mw.CreateFormFile(field, filename)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(content)
	} else {
		mw.WriteField("other", "value")
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func (e *testEnv) upload(t *testing.T, filename string, content []byte, headers map[string]string) (*http.Response, string) {
	t.Helper()
	body, ct := multipartBody(t, "file", filename, content)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/upload.php", body)
	req.Header.Set("Content-Type", ct)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func filesInDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestIndexMatchesPHPOutput(t *testing.T) {
	e := newTestEnv(t, nil)
	for _, path := range []string{"/", "/index.php"} {
		resp, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		want := `{
    "actions": [
        {
            "action": "upload",
            "url": "https://upload.example.com/upload.php",
            "method": "POST"
        }
    ]
}
`
		if string(b) != want {
			t.Errorf("%s: got\n%s\nwant\n%s", path, b, want)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content type %q", ct)
		}
	}
}

func TestOptionsPreflight(t *testing.T) {
	e := newTestEnv(t, nil)
	req, _ := http.NewRequest(http.MethodOptions, e.srv.URL+"/upload.php", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" ||
		resp.Header.Get("Access-Control-Allow-Methods") != "POST, OPTIONS" ||
		!strings.Contains(resp.Header.Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("bad CORS headers: %v", resp.Header)
	}
}

func TestGetUploadIs405(t *testing.T) {
	e := newTestEnv(t, nil)
	resp, err := http.Get(e.srv.URL + "/upload.php")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 405 || string(b) != "Use POST to upload files\n" {
		t.Fatalf("got %d %q", resp.StatusCode, b)
	}
}

func TestNoFile(t *testing.T) {
	e := newTestEnv(t, nil)
	// Multipart without a "file" field.
	body, ct := multipartBody(t, "", "", nil)
	resp, err := http.Post(e.srv.URL+"/upload.php", ct, body)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || string(b) != "No file uploaded\n" {
		t.Fatalf("got %d %q", resp.StatusCode, b)
	}
	// Not multipart at all.
	resp, err = http.Post(e.srv.URL+"/upload.php", "text/plain", strings.NewReader("hi"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("non-multipart: got %d", resp.StatusCode)
	}
}

func TestUploadAndDownload(t *testing.T) {
	e := newTestEnv(t, nil)
	content := []byte("\x89PNG\r\n\x1a\nfake png data")
	resp, body := e.upload(t, "Photo.PNG", content, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Error("missing CORS header on upload response")
	}
	var out struct{ URL string }
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.URL, "https://upload.example.com/uploads/") || !strings.HasSuffix(out.URL, ".png") {
		t.Fatalf("unexpected url %q", out.URL)
	}
	if !strings.HasPrefix(body, "{\n    \"url\": \"https://") || !strings.HasSuffix(body, "}\n") {
		t.Errorf("response not formatted like PHP: %q", body)
	}

	path := strings.TrimPrefix(out.URL, "https://upload.example.com")
	got, err := http.Get(e.srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(got.Body)
	got.Body.Close()
	if got.StatusCode != 200 || !bytes.Equal(b, content) {
		t.Fatalf("download: %d %q", got.StatusCode, b)
	}
	for k, v := range map[string]string{
		"Content-Type":            "image/png",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "default-src 'none'; sandbox",
	} {
		if got.Header.Get(k) != v {
			t.Errorf("header %s = %q, want %q", k, got.Header.Get(k), v)
		}
	}
}

func TestDangerousExtensionsRejected(t *testing.T) {
	e := newTestEnv(t, nil)
	for _, name := range []string{"shell.php", "x.phtml", "page.html", "img.svg", "a.js", "noext", "x.png.php", "x."} {
		resp, body := e.upload(t, name, []byte("<?php system($_GET['c']); ?>"), nil)
		if resp.StatusCode != 415 || body != "File type not allowed\n" {
			t.Errorf("%s: got %d %q", name, resp.StatusCode, body)
		}
	}
	if files := filesInDir(t, e.dir); len(files) != 0 {
		t.Fatalf("files written: %v", files)
	}
}

func TestPathTraversalFilenameIgnored(t *testing.T) {
	e := newTestEnv(t, nil)
	resp, body := e.upload(t, "../../../etc/evil.png", []byte("x"), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	files := filesInDir(t, e.dir)
	if len(files) != 1 || strings.Contains(files[0], "evil") {
		t.Fatalf("unexpected files %v", files)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.dir), "evil.png")); err == nil {
		t.Fatal("file escaped upload dir")
	}
}

func TestToken(t *testing.T) {
	e := newTestEnv(t, map[string]string{"UPLOAD_TOKEN": "s3cret"})
	cases := []struct {
		header string
		want   int
	}{
		{"", 401},
		{"Bearer wrong", 401},
		{"s3cret", 401},
		{"Bearer s3cret", 200},
	}
	for _, c := range cases {
		h := map[string]string{}
		if c.header != "" {
			h["Authorization"] = c.header
		}
		resp, body := e.upload(t, "a.txt", []byte("hi"), h)
		if resp.StatusCode != c.want {
			t.Errorf("Authorization %q: got %d %q, want %d", c.header, resp.StatusCode, body, c.want)
		}
	}
	// Without a configured token no header is needed.
	open := newTestEnv(t, nil)
	if resp, _ := open.upload(t, "a.txt", []byte("hi"), nil); resp.StatusCode != 200 {
		t.Errorf("open mode: got %d", resp.StatusCode)
	}
}

func TestFileTooLarge(t *testing.T) {
	e := newTestEnv(t, map[string]string{"MAX_FILE_SIZE": "1000"})
	resp, body := e.upload(t, "a.txt", bytes.Repeat([]byte("a"), 1001), nil)
	if resp.StatusCode != 413 {
		t.Fatalf("got %d %q", resp.StatusCode, body)
	}
	// Well beyond the MaxBytesReader limit as well.
	resp, body = e.upload(t, "a.txt", bytes.Repeat([]byte("a"), 3*1024*1024), nil)
	if resp.StatusCode != 413 {
		t.Fatalf("huge: got %d %q", resp.StatusCode, body)
	}
	if files := filesInDir(t, e.dir); len(files) != 0 {
		t.Fatalf("files left behind: %v", files)
	}
	if resp, _ := e.upload(t, "a.txt", bytes.Repeat([]byte("a"), 1000), nil); resp.StatusCode != 200 {
		t.Fatalf("exact limit: got %d", resp.StatusCode)
	}
}

func TestStorageLimit(t *testing.T) {
	e := newTestEnv(t, map[string]string{"MAX_STORAGE": "100"})
	if resp, _ := e.upload(t, "a.txt", bytes.Repeat([]byte("a"), 60), nil); resp.StatusCode != 200 {
		t.Fatalf("first: %d", resp.StatusCode)
	}
	resp, body := e.upload(t, "b.txt", bytes.Repeat([]byte("b"), 41), nil)
	if resp.StatusCode != 500 || body != "Storage limit reached\n" {
		t.Fatalf("second: %d %q", resp.StatusCode, body)
	}
	if resp, _ := e.upload(t, "c.txt", bytes.Repeat([]byte("c"), 40), nil); resp.StatusCode != 200 {
		t.Fatalf("fits exactly: %d", resp.StatusCode)
	}
	// Deleting files by hand frees space again.
	for _, f := range filesInDir(t, e.dir) {
		os.Remove(filepath.Join(e.dir, f))
	}
	if resp, _ := e.upload(t, "d.txt", bytes.Repeat([]byte("d"), 90), nil); resp.StatusCode != 200 {
		t.Fatalf("after cleanup: %d", resp.StatusCode)
	}
}

func TestConcurrentUploadsRespectLimit(t *testing.T) {
	e := newTestEnv(t, map[string]string{"MAX_STORAGE": "100000"})
	var wg sync.WaitGroup
	var mu sync.Mutex
	statuses := map[int]int{}
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, _ := e.upload(t, "a.txt", bytes.Repeat([]byte("x"), 15000), nil)
			mu.Lock()
			statuses[resp.StatusCode]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if statuses[200] == 0 || statuses[200]+statuses[500] != 20 {
		t.Fatalf("unexpected statuses %v", statuses)
	}
	var total int64
	for _, f := range filesInDir(t, e.dir) {
		if strings.HasPrefix(f, tmpPrefix) {
			t.Errorf("temp file left: %s", f)
		}
		info, _ := os.Stat(filepath.Join(e.dir, f))
		total += info.Size()
	}
	if total > 100000 {
		t.Fatalf("limit exceeded: %d bytes", total)
	}
	// In-flight uploads reserve space, so how many succeed depends on timing;
	// what matters is that the limit holds and the books balance.
	if total != int64(statuses[200])*15000 {
		t.Fatalf("disk has %d bytes but %d uploads succeeded", total, statuses[200])
	}
}

func TestFileServingRejectsBadNames(t *testing.T) {
	e := newTestEnv(t, nil)
	os.WriteFile(filepath.Join(e.dir, "abc.php"), []byte("<?php"), 0o640)
	os.WriteFile(filepath.Join(e.dir, ".tmp-123"), []byte("x"), 0o640)
	os.WriteFile(filepath.Join(e.dir, "65a1b2c3d4e5f.JPG"), []byte("old"), 0o640)

	for _, p := range []string{"/uploads/abc.php", "/uploads/.tmp-123", "/uploads/..%2fmain.go", "/uploads/missing.png", "/uploads/"} {
		resp, err := http.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s: got %d", p, resp.StatusCode)
		}
	}
	// Old PHP-era name with an upper case extension still works.
	resp, err := http.Get(e.srv.URL + "/uploads/65a1b2c3d4e5f.JPG")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Errorf("old file: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestConfigValidation(t *testing.T) {
	bad := []map[string]string{
		{},
		{"PUBLIC_BASE_URL": "upload.example.com"},
		{"PUBLIC_BASE_URL": "ftp://x"},
		{"PUBLIC_BASE_URL": "https://x", "MAX_STORAGE": "abc"},
		{"PUBLIC_BASE_URL": "https://x", "MAX_FILE_SIZE": "-1"},
		{"PUBLIC_BASE_URL": "https://x", "ALLOWED_EXTENSIONS": "png,../x"},
	}
	for _, env := range bad {
		if _, err := LoadConfig(func(k string) string { return env[k] }); err == nil {
			t.Errorf("expected error for %v", env)
		}
	}
	env := map[string]string{"PUBLIC_BASE_URL": "https://x/", "APP_PORT": "8000", "ALLOWED_EXTENSIONS": " PNG, .jpg "}
	cfg, err := LoadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicBaseURL != "https://x" || cfg.ListenAddr != "127.0.0.1:8000" || !cfg.AllowedExts["png"] || !cfg.AllowedExts["jpg"] || len(cfg.AllowedExts) != 2 {
		t.Fatalf("unexpected config %+v", cfg)
	}
}
