package proc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const killedExit = 137

type Options struct {
	Env     map[string]string
	Input   []byte
	Timeout time.Duration
	OnLine  func(line, stream string)
	Dir     string
	// MaxBytes caps the output kept; the process group is killed once it's reached.
	MaxBytes int
}

type Result struct {
	Stdout []byte
	Stderr []byte
	Text   string
	Code   int
	Killed bool
}

type lineWriter struct {
	mu      *sync.Mutex
	stream  string
	buf     *bytes.Buffer
	text    *strings.Builder
	pending []byte
	onLine  func(string, string)
	size    *int
	max     int
	full    func()
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	if w.max > 0 {
		room := w.max - *w.size
		if room <= 0 {
			return n, nil
		}
		if len(p) > room {
			p = p[:room]
		}
		*w.size += len(p)
		if *w.size >= w.max {
			w.full()
		}
	}
	w.buf.Write(p)
	w.text.Write(p)
	if w.onLine == nil {
		return n, nil
	}
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			break
		}
		w.pending = append(w.pending, p[:i]...)
		w.emit()
		p = p[i+1:]
	}
	w.pending = append(w.pending, p...)
	return n, nil
}

func (w *lineWriter) emit() {
	w.onLine(string(bytes.TrimSuffix(w.pending, []byte("\r"))), w.stream)
	w.pending = w.pending[:0]
}

func (w *lineWriter) flush() {
	if w.onLine != nil && len(w.pending) > 0 {
		w.emit()
	}
}

// Run runs bin in its own process group and kills the whole group on timeout, cancel, a full output cap, and once bin exits.
func Run(ctx context.Context, bin string, args []string, env []string, opts Options) (Result, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Dir = opts.Dir
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.SysProcAttr = processGroupAttr()
	var stdout, stderr bytes.Buffer
	var text strings.Builder
	mu := &sync.Mutex{}
	size := 0
	var fullOnce sync.Once
	full := func() { fullOnce.Do(func() { go killGroup(cmd) }) }
	outW := &lineWriter{mu: mu, stream: "stdout", buf: &stdout, text: &text, onLine: opts.OnLine, size: &size, max: opts.MaxBytes, full: full}
	errW := &lineWriter{mu: mu, stream: "stderr", buf: &stderr, text: &text, onLine: opts.OnLine, size: &size, max: opts.MaxBytes, full: full}
	cmd.Stdout = outW
	cmd.Stderr = errW
	if opts.Input != nil {
		cmd.Stdin = bytes.NewReader(opts.Input)
	} else {
		cmd.Stdin = io.LimitReader(bytes.NewReader(nil), 0)
	}
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var timer <-chan time.Time
	if opts.Timeout > 0 {
		t := time.NewTimer(opts.Timeout)
		defer t.Stop()
		timer = t.C
	}
	killed := false
	var waitErr error
	select {
	case waitErr = <-done:
	case <-timer:
		killed = true
		killGroup(cmd)
		waitErr = <-done
	case <-ctx.Done():
		killed = true
		killGroup(cmd)
		waitErr = <-done
	}
	killGroup(cmd)
	outW.flush()
	errW.flush()
	code := 0
	if errors.Is(waitErr, exec.ErrWaitDelay) && cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
		if code < 0 {
			code = killedExit
		}
		waitErr = nil
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
			if code < 0 {
				code = killedExit
			}
		} else {
			return Result{}, waitErr
		}
	}
	return Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), Text: text.String(), Code: code, Killed: killed}, nil
}

// StartGroup starts cmd in its own process group, for callers that talk to it over pipes.
func StartGroup(cmd *exec.Cmd) error {
	cmd.SysProcAttr = processGroupAttr()
	return cmd.Start()
}

func KillGroup(cmd *exec.Cmd) { killGroup(cmd) }

func TermGroup(cmd *exec.Cmd) { termGroup(cmd) }
