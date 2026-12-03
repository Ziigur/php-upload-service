package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const tmpPrefix = ".tmp-"

var (
	ErrStorageFull  = errors.New("storage limit reached")
	ErrFileTooLarge = errors.New("file too large")
)

// Storage writes uploaded files into a directory and enforces a total size
// limit. Space is reserved while the upload streams in, so concurrent uploads
// cannot together exceed the limit.
type Storage struct {
	dir string
	max int64

	mu        sync.Mutex
	committed int64 // bytes in finished files on disk
	pending   int64 // bytes reserved by uploads in progress
}

func NewStorage(dir string, max int64) (*Storage, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	s := &Storage{dir: dir, max: max}
	// Remove temp files left over from a crash.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tmpPrefix) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	if s.committed, err = s.scan(); err != nil {
		return nil, err
	}
	return s, nil
}

// Used returns the bytes currently stored or reserved.
func (s *Storage) Used() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.committed + s.pending
}

// scan sums the size of finished files on disk (temp files are counted in pending).
func (s *Storage) scan() (int64, error) {
	var total int64
	err := filepath.WalkDir(s.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), tmpPrefix) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func (s *Storage) reserve(n int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.committed+s.pending+n <= s.max {
		s.pending += n
		return true
	}
	// Files may have been deleted by hand since the last scan: recount once.
	if c, err := s.scan(); err == nil {
		s.committed = c
	}
	if s.committed+s.pending+n <= s.max {
		s.pending += n
		return true
	}
	return false
}

func (s *Storage) release(n int64) {
	s.mu.Lock()
	s.pending -= n
	s.mu.Unlock()
}

func (s *Storage) commit(n int64) {
	s.mu.Lock()
	s.pending -= n
	s.committed += n
	s.mu.Unlock()
}

// Save streams r into a new file named <random>.<ext> and returns the name.
// ext must already be validated by the caller.
func (s *Storage) Save(r io.Reader, ext string, maxFile int64) (name string, err error) {
	tmp, err := os.CreateTemp(s.dir, tmpPrefix+"*")
	if err != nil {
		return "", err
	}
	var written int64
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			s.release(written)
		}
	}()

	buf := make([]byte, 32*1024)
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			if written+int64(n) > maxFile {
				return "", ErrFileTooLarge
			}
			if !s.reserve(int64(n)) {
				return "", ErrStorageFull
			}
			written += int64(n)
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				return "", werr
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}

	if err = tmp.Chmod(0o640); err != nil {
		return "", err
	}
	if err = tmp.Sync(); err != nil {
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if name, err = randomName(ext); err != nil {
		return "", err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(s.dir, name)); err != nil {
		return "", err
	}
	s.commit(written)
	return name, nil
}

func randomName(ext string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b) + "." + ext, nil
}
