package main

import (
	"io"
	"os"
	"path/filepath"
	"sync"
)

// runLog is where the run's log goes: the process's own stderr while it can be written, and,
// once a write to it fails — the terminal hung up, or the `tee` the run was piped into ended
// with it — run.log in the crash directory, the file that `tee -a` was appending, else
// ~/.einsteinos/run.log. 12/11 the operator's connection to the machine dropped twice with the
// run piped into `tee -a $C/run.log`; a run that outlives its terminal (keepOnHangup) would
// otherwise write its log to nowhere.
type runLog struct {
	mu       sync.Mutex
	w        io.Writer
	switched bool
}

func newRunLog(w io.Writer) *runLog { return &runLog{w: w} }

func runLogPath() string {
	if d := os.Getenv("EINSTEINOS_CRASH_DIR"); d != "" {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return filepath.Join(d, "run.log")
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".einsteinos", "run.log")
}

func (l *runLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.w.Write(p); err == nil || l.switched {
		return len(p), nil
	}
	path := runLogPath()
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return len(p), nil
	}
	l.w, l.switched = f, true
	f.WriteString("claudeweb: the terminal or the pipe the log was written to is gone — the log goes on here\n")
	f.Write(p)
	return len(p), nil
}
