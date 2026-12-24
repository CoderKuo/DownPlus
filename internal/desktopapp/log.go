package desktopapp

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

// Only lifecycle events with task IDs and status codes are logged. This
// writer is deliberately not installed as the process-wide default logger.
type Log struct {
	mu    sync.Mutex
	path  string
	file  *os.File
	size  int64
	limit int64
}

func OpenLog(dir string) (*Log, error) {
	path := filepath.Join(dir, "logs")
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() {
		return nil, errors.New("应用日志目录不可用")
	}
	l := &Log{path: filepath.Join(path, "downplus.log"), limit: 2 << 20}
	return l, l.open()
}
func (l *Log) open() error {
	if st, err := os.Lstat(l.path); err == nil && !st.Mode().IsRegular() {
		return errors.New("应用日志不是普通文件")
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	l.file = f
	l.size = st.Size()
	return nil
}
func (l *Log) Logger() *slog.Logger { return slog.New(slog.NewJSONHandler(l, nil)) }
func (l *Log) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, os.ErrClosed
	}
	if l.size > 0 && l.size+int64(len(data)) > l.limit {
		if err := l.file.Close(); err != nil {
			return 0, err
		}
		l.file = nil
		err := os.Rename(l.path, l.path+".1")
		if reopenErr := l.open(); reopenErr != nil {
			return 0, reopenErr
		}
		if err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(data)
	l.size += int64(n)
	return n, err
}
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}
