// Package logging configures structured diagnostics without recording secrets.
package logging

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
)

type Config struct {
	Output     string `json:"output"`
	Level      string `json:"level"`
	File       string `json:"file,omitempty"`
	MaxSizeMB  int    `json:"max_size_mb,omitempty"`
	MaxBackups int    `json:"max_backups,omitempty"`
	MaxAgeDays int    `json:"max_age_days,omitempty"`
}

func (c Config) Normalize() (Config, error) {
	if c.Output == "" {
		c.Output = "stdout"
	}
	if c.Level == "" {
		c.Level = "info"
	}
	if c.MaxSizeMB == 0 {
		c.MaxSizeMB = 10
	}
	if c.MaxBackups == 0 {
		c.MaxBackups = 5
	}
	if c.Output != "stdout" && c.Output != "file" {
		return c, errors.New("logging output must be stdout or file")
	}
	if c.Output == "file" && (!filepath.IsAbs(c.File) || filepath.Clean(c.File) == string(filepath.Separator)) {
		return c, errors.New("file logging requires an absolute file path")
	}
	if c.Output == "stdout" && c.File != "" {
		return c, errors.New("stdout logging must not specify a file")
	}
	switch c.Level {
	case "debug", "info", "warn", "error":
	default:
		return c, errors.New("invalid logging level")
	}
	if c.MaxSizeMB < 1 || c.MaxSizeMB > 1024 || c.MaxBackups < 1 || c.MaxBackups > 100 || c.MaxAgeDays < 0 || c.MaxAgeDays > 3650 {
		return c, errors.New("invalid log rotation limits")
	}
	return c, nil
}

// New never includes OS errors or configuration values in diagnostics. Callers
// must close the returned writer after all HTTP handlers have finished.
func New(config Config, stdout io.Writer) (*slog.Logger, io.Closer, error) {
	c, err := config.Normalize()
	if err != nil {
		return nil, nil, err
	}
	var writer io.Writer = stdout
	var closer io.Closer = noopCloser{}
	if c.Output == "file" {
		file, err := openRotating(c.File, int64(c.MaxSizeMB)<<20, c.MaxBackups, c.MaxAgeDays)
		if err != nil {
			return nil, nil, errors.New("could not open rotating log file")
		}
		writer, closer = file, file
	}
	if writer == nil {
		return nil, nil, errors.New("logging output is unavailable")
	}
	var level slog.Level
	_ = level.UnmarshalText([]byte(c.Level))
	writer = &checkedWriter{writer: writer}
	return slog.New(slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: level})), closer, nil
}

type noopCloser struct{}

func (noopCloser) Close() error { return nil }

// slog does not surface Handle errors to callers. Report a write failure once to
// stderr (normally journald), without echoing the failed entry or OS error.
type checkedWriter struct {
	writer io.Writer
	warned atomic.Bool
}

func (w *checkedWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil && w.warned.CompareAndSwap(false, true) {
		_, _ = fmt.Fprintln(os.Stderr, "structured log output failed; subsequent write failures suppressed")
	}
	return n, err
}
