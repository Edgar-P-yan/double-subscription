package logging

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rotatingWriter is a single-process, size-bounded append sink. One current file
// plus at most backups numbered archives are retained. Do not share its path
// across processes or run external logrotate against it.
type rotatingWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	backups  int
	maxAge   time.Duration
	file     *os.File
	size     int64
	closed   bool
}

func openRotating(path string, maxBytes int64, backups, ageDays int) (*rotatingWriter, error) {
	w := &rotatingWriter{path: path, maxBytes: maxBytes, backups: backups, maxAge: time.Duration(ageDays) * 24 * time.Hour}
	if err := w.prune(); err != nil {
		return nil, err
	}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *rotatingWriter) open() error {
	if info, err := os.Lstat(w.path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("log path is not a regular file")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("log path is not a regular file")
	}
	if err == nil {
		err = f.Chmod(0600)
	}
	if err != nil {
		f.Close()
		return err
	}
	w.file, w.size = f, info.Size()
	return nil
}

// Prune only this sink's regular, canonically numbered archives. Age retention
// applies to archives, and is evaluated at startup and each size rotation.
func (w *rotatingWriter) prune() error {
	entries, err := os.ReadDir(filepath.Dir(w.path))
	if err != nil {
		return err
	}
	prefix := filepath.Base(w.path) + "."
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) || !entry.Type().IsRegular() {
			continue
		}
		suffix := strings.TrimPrefix(entry.Name(), prefix)
		n, err := strconv.Atoi(suffix)
		if err != nil || n < 1 || strconv.Itoa(n) != suffix {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if n > w.backups || (w.maxAge > 0 && time.Since(info.ModTime()) > w.maxAge) {
			if err := os.Remove(filepath.Join(filepath.Dir(w.path), entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *rotatingWriter) rotate() (err error) {
	for i := 1; i <= w.backups; i++ {
		info, statErr := os.Lstat(w.path + "." + strconv.Itoa(i))
		if statErr != nil && !os.IsNotExist(statErr) {
			return statErr
		}
		if statErr == nil && !info.Mode().IsRegular() {
			return errors.New("log archive path is not a regular file")
		}
	}
	if err = w.file.Close(); err != nil {
		w.file = nil
		return err
	}
	w.file = nil
	defer func() {
		// Recover a usable append file after a partial rotation failure.
		if w.file == nil {
			openErr := w.open()
			if err == nil {
				err = openErr
			}
		}
	}()
	if err = w.prune(); err != nil {
		return err
	}
	last := w.path + "." + strconv.Itoa(w.backups)
	if err = os.Remove(last); err != nil && !os.IsNotExist(err) {
		return err
	}
	for i := w.backups - 1; i >= 1; i-- {
		if err = os.Rename(w.path+"."+strconv.Itoa(i), w.path+"."+strconv.Itoa(i+1)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err = os.Rename(w.path, w.path+".1"); err != nil {
		return err
	}
	err = nil
	return nil
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	if int64(len(p)) > w.maxBytes {
		return 0, errors.New("log entry exceeds rotation size")
	}
	if w.file == nil {
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	if n < len(p) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

func (w *rotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.file == nil {
		return nil
	}
	syncErr := w.file.Sync()
	closeErr := w.file.Close()
	w.file = nil
	return errors.Join(syncErr, closeErr)
}
