package logging

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfigurationAndStdout(t *testing.T) {
	c, err := (Config{}).Normalize()
	if err != nil || c.Output != "stdout" || c.Level != "info" || c.MaxSizeMB != 10 || c.MaxBackups != 5 {
		t.Fatal("incorrect defaults")
	}
	for _, c := range []Config{
		{Output: "other"}, {Level: "verbose"}, {Output: "file"}, {Output: "file", File: "relative"},
		{Output: "file", File: "/"}, {Output: "stdout", File: "/unexpected"},
		{MaxSizeMB: -1}, {MaxSizeMB: 1025}, {MaxBackups: -1}, {MaxBackups: 101}, {MaxAgeDays: -1}, {MaxAgeDays: 3651},
	} {
		if _, err := c.Normalize(); err == nil {
			t.Fatal("accepted invalid log configuration")
		}
	}
	var out bytes.Buffer
	logger, closer, err := New(Config{}, &out)
	if err != nil {
		t.Fatal(err)
	}
	logger.Debug("hidden")
	logger.Info("visible", "count", 2)
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if json.Unmarshal(out.Bytes(), &event) != nil || event["msg"] != "visible" || event["count"] != float64(2) {
		t.Fatal("stdout output is not level-filtered JSON")
	}
	if _, _, err := New(Config{}, nil); err == nil {
		t.Fatal("accepted absent stdout")
	}
	if _, _, err := New(Config{Output: "file", File: filepath.Join(t.TempDir(), "absent", "log")}, nil); err == nil || strings.Contains(err.Error(), "absent") {
		t.Fatal("log opening failed silently or disclosed a path")
	}
}

func TestRotatesAndRetainsBoundedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	w, err := openRotating(path, 20, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if _, err := w.Write([]byte("123456789\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("closed")); err == nil {
		t.Fatal("wrote after close")
	}
	if err := w.Close(); err != nil {
		t.Fatal("close was not idempotent")
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 3 {
		t.Fatal("incorrect backup count")
	}
	for _, entry := range entries {
		info, _ := entry.Info()
		if info.Size() > 20 || info.Mode().Perm() != 0600 {
			t.Fatal("unbounded file or unsafe permissions")
		}
	}
	w, err = openRotating(path, 20, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := os.Stat(path + ".2"); !os.IsNotExist(err) {
		t.Fatal("lowered backup limit left excess archives")
	}
	if _, err := w.Write(bytes.Repeat([]byte("x"), 21)); err == nil {
		t.Fatal("allowed oversized log entry")
	}
}

func TestFileLoggerIntegration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.jsonl")
	var stdout bytes.Buffer
	logger, closer, err := New(Config{Output: "file", Level: "debug", File: path, MaxSizeMB: 1, MaxBackups: 1}, &stdout)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		logger.Debug("large_synthetic_record", "payload", strings.Repeat("x", 300000))
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if stdout.Len() != 0 || len(entries) != 2 {
		t.Fatal("file output wrote to stdout or retained the wrong archive count")
	}
	for _, entry := range entries {
		info, _ := entry.Info()
		if info.Size() > 1<<20 {
			t.Fatal("file logger exceeded size limit")
		}
		content, _ := os.ReadFile(filepath.Join(filepath.Dir(path), entry.Name()))
		for _, line := range bytes.Split(bytes.TrimSpace(content), []byte("\n")) {
			if !json.Valid(line) {
				t.Fatal("rotation split a JSON record")
			}
		}
	}
}

func TestAppendAndAgeRetention(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "service.log")
	for _, name := range []string{"service.log", "service.log.1", "service.log.2", "service.log.9", "service.log.notes", "service.log.01"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path+".1", old, old); err != nil {
		t.Fatal(err)
	}
	w, err := openRotating(path, 100, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("new\n")); err != nil {
		t.Fatal(err)
	}
	w.Close()
	content, _ := os.ReadFile(path)
	if string(content) != "old\nnew\n" {
		t.Fatal("reopening truncated existing logs")
	}
	for _, suffix := range []string{".1", ".9"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Fatal("expired/excess archive was retained")
		}
	}
	for _, suffix := range []string{".2", ".notes", ".01"} {
		if _, err := os.Stat(path + suffix); err != nil {
			t.Fatal("removed a fresh archive or unrelated file")
		}
	}
}

func TestConcurrentWritesKeepCompleteRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	w, err := openRotating(path, 128, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Go(func() {
			record, _ := json.Marshal(map[string]int{"i": i})
			if _, err := w.Write(append(record, '\n')); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	w.Close()
	entries, _ := os.ReadDir(filepath.Dir(path))
	seen := map[int]bool{}
	for _, entry := range entries {
		content, _ := os.ReadFile(filepath.Join(filepath.Dir(path), entry.Name()))
		for _, line := range bytes.Split(bytes.TrimSpace(content), []byte("\n")) {
			var record map[string]int
			if json.Unmarshal(line, &record) != nil || seen[record["i"]] {
				t.Fatal("partial or duplicate record after rotation")
			}
			seen[record["i"]] = true
		}
	}
	if len(seen) != 100 {
		t.Fatal("lost concurrent log records")
	}
}

func TestRejectsNonRegularLogAndArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	if err := os.Symlink(filepath.Join(t.TempDir(), "target"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := openRotating(path, 10, 1, 0); err == nil {
		t.Fatal("accepted symlink as active log")
	}
	path = filepath.Join(t.TempDir(), "service.log")
	w, err := openRotating(path, 10, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("123456789\n"))
	if err := os.Mkdir(path+".1", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("next")); err == nil {
		t.Fatal("overwrote a non-regular archive")
	}
	if info, err := os.Stat(path + ".1"); err != nil || !info.IsDir() {
		t.Fatal("deleted an unrelated directory")
	}
}
