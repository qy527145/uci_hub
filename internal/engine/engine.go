// Package engine starts and supervises a UCI engine subprocess speaking the
// standard stdio line protocol.
package engine

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Config describes how to start an engine process.
type Config struct {
	Path string
	Args []string
	Env  []string // extra KEY=VALUE pairs appended to the parent environment
	Dir  string
	// Stderr receives the engine's stderr. Nil discards it.
	Stderr io.Writer
}

// ErrClosed is returned when writing after the engine has been closed.
var ErrClosed = errors.New("engine: closed")

// Engine is one running UCI engine process.
type Engine struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser

	lines chan string
	done  chan struct{}

	mu      sync.Mutex
	writeMu sync.Mutex
	closed  bool
	err     error
}

// Start launches the engine and begins reading stdout lines.
func Start(cfg Config) (*Engine, error) {
	if cfg.Path == "" {
		return nil, errors.New("engine: empty path")
	}
	// A relative path names a file on disk, not an entry in $PATH. Going
	// through exec.Command with a bare name would run LookPath, which ignores
	// the working directory, so "pikafish" passed validation and then failed
	// to start. Resolve first; execve then takes it as a normal path.
	path := cfg.Path
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("engine: resolve %q: %w", cfg.Path, err)
		}
		path = abs
	}
	cmd := exec.Command(path, cfg.Args...)
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	if len(cfg.Env) > 0 {
		cmd.Env = append(os.Environ(), cfg.Env...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if cfg.Stderr != nil {
		cmd.Stderr = cfg.Stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("engine: start %q: %w", cfg.Path, err)
	}

	e := &Engine{
		cmd:   cmd,
		stdin: stdin,
		lines: make(chan string, 256),
		done:  make(chan struct{}),
	}
	go e.readLoop(stdout)
	go e.waitLoop()
	return e, nil
}

func (e *Engine) readLoop(r io.Reader) {
	defer close(e.lines)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		e.lines <- line
	}
}

func (e *Engine) waitLoop() {
	err := e.cmd.Wait()
	e.mu.Lock()
	e.err = err
	e.mu.Unlock()
	close(e.done)
}

// Lines streams the engine's stdout, one line per value. The channel closes
// when the process exits.
func (e *Engine) Lines() <-chan string { return e.lines }

// Done is closed when the engine process exits.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Err reports the process exit error, if any, once Done is closed.
func (e *Engine) Err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}

// Send writes one UCI command line to the engine.
func (e *Engine) Send(line string) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if _, err := io.WriteString(e.stdin, line+"\n"); err != nil {
		return fmt.Errorf("engine: write: %w", err)
	}
	return nil
}

// Close asks the engine to quit, escalating to a kill if it does not exit.
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		<-e.done
		return nil
	}
	e.closed = true
	e.mu.Unlock()

	e.writeMu.Lock()
	_, _ = io.WriteString(e.stdin, "quit\n")
	_ = e.stdin.Close()
	e.writeMu.Unlock()

	select {
	case <-e.done:
	case <-time.After(2 * time.Second):
		if e.cmd.Process != nil {
			_ = e.cmd.Process.Kill()
		}
		<-e.done
	}
	return nil
}
