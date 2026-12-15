// Package applog 把 App 进程的输出写进按大小滚动的日志文件，并支持读取末尾若干行。
package applog

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultMaxBytes = 10 << 20
	DefaultKeep     = 3
	maxLineBytes    = 64 << 10
)

// File 是一个 App 的日志文件，可以被多个 Stream 并发写入。
type File struct {
	path     string
	maxBytes int64
	keep     int

	// Echo 非 nil 时，每一行同时写到这里（moe dev 打印到终端）。开始写日志前设置。
	Echo io.Writer

	mu   sync.Mutex
	file *os.File
	size int64
}

func Open(path string) (*File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f := &File{path: path, maxBytes: DefaultMaxBytes, keep: DefaultKeep}
	if err := f.open(); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *File) open() error {
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	f.file, f.size = file, info.Size()
	return nil
}

// Line 写入一行，前面加时间和来源（out、err、moe）。
func (f *File) Line(source string, text string) {
	line := fmt.Sprintf("%s %s %s\n", time.Now().Format("2006-01-02T15:04:05.000Z07:00"), source, text)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return
	}
	if f.size+int64(len(line)) > f.maxBytes {
		f.rotate()
	}
	n, _ := f.file.WriteString(line)
	f.size += int64(n)
	if f.Echo != nil {
		fmt.Fprintf(f.Echo, "%s | %s\n", source, text)
	}
}

// Printf 写一条平台自己的日志（如启动、退出、重启）。
func (f *File) Printf(format string, args ...any) { f.Line("moe", fmt.Sprintf(format, args...)) }

// Writer 返回把每次写入记成一行的 io.Writer（给 slog 用）。
func (f *File) Writer(source string) io.Writer { return lineWriter{f, source} }

type lineWriter struct {
	file   *File
	source string
}

func (w lineWriter) Write(p []byte) (int, error) {
	w.file.Line(w.source, strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func (f *File) rotate() {
	f.file.Close()
	for i := f.keep - 1; i >= 1; i-- {
		os.Rename(fmt.Sprintf("%s.%d", f.path, i), fmt.Sprintf("%s.%d", f.path, i+1))
	}
	os.Rename(f.path, f.path+".1")
	if err := f.open(); err != nil {
		f.file = nil
	}
}

func (f *File) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}

// Stream 返回一个按行写入 File 的 io.WriteCloser，用作子进程的 stdout 或 stderr。
func (f *File) Stream(source string) io.WriteCloser {
	return &stream{file: f, source: source}
}

type stream struct {
	file    *File
	source  string
	mu      sync.Mutex
	pending []byte
}

func (s *stream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = append(s.pending, p...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			break
		}
		s.file.Line(s.source, strings.TrimRight(string(s.pending[:i]), "\r"))
		s.pending = s.pending[i+1:]
	}
	if len(s.pending) > maxLineBytes {
		s.file.Line(s.source, string(s.pending))
		s.pending = s.pending[:0]
	}
	return len(p), nil
}

func (s *stream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) > 0 {
		s.file.Line(s.source, string(s.pending))
		s.pending = nil
	}
	return nil
}

// Tail 读取日志末尾 n 行，必要时包括上一份滚动文件。
func Tail(path string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	var lines []string
	for _, p := range []string{path, path + ".1"} {
		data, err := readTail(p, int64(n)*512+maxLineBytes)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		text := strings.TrimRight(string(data), "\n")
		if text == "" {
			continue
		}
		lines = append(strings.Split(text, "\n"), lines...)
		if len(lines) >= n {
			break
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

// readTail 读文件最后 limit 字节，并去掉被截断的第一行。
func readTail(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	offset := max(info.Size()-limit, 0)
	data := make([]byte, info.Size()-offset)
	if _, err := file.ReadAt(data, offset); err != nil && err != io.EOF {
		return nil, err
	}
	if offset > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return data, nil
}
