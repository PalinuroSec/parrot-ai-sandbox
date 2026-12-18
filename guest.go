package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Every invocation owns one journal. Concurrent tools cannot interleave records
// across calls; stdout and stderr share this call's sequence and byte budget.
type journal struct {
	mu          sync.Mutex
	file        *os.File
	trace, span string
	remaining   int
}

func (j *journal) record(kind string, value any) error {
	event := struct {
		Time  time.Time `json:"time"`
		Trace string    `json:"trace_id"`
		Span  string    `json:"span_id"`
		Kind  string    `json:"event"`
		Value any       `json:"value"`
	}{time.Now().UTC(), j.trace, j.span, kind, value}
	if err := json.NewEncoder(j.file).Encode(event); err != nil {
		return err
	}
	return j.file.Sync()
}

type recordedStream struct {
	j      *journal
	name   string
	dst    io.Writer
	cancel context.CancelCauseFunc
}

func (s recordedStream) Write(p []byte) (int, error) {
	s.j.mu.Lock()
	defer s.j.mu.Unlock()
	if len(p) > s.j.remaining {
		err := errors.New("per-call output limit reached; session stopped")
		s.cancel(err)
		return 0, err
	}
	if err := s.j.record(s.name, p); err != nil {
		s.cancel(err)
		return 0, err
	}
	s.j.remaining -= len(p)
	return s.dst.Write(p)
}

func guest(parent context.Context, args []string) error {
	return runGuest(parent, args, os.Stdin, os.Stdout, os.Stderr)
}

func runGuest(parent context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	var argv []string
	switch {
	case len(args) == 2 && args[0] == "-c":
		argv = []string{"/bin/bash", "-c", args[1]}
	case len(args) >= 2 && args[0] == "guest":
		argv = args[1:]
	default:
		return errors.New("unsupported runner invocation")
	}
	cid := os.Getenv("PARROT_CONTAINER")
	if len(cid) != 64 || os.Getenv("PARROT_AUDIT") == "" {
		return errors.New("missing session configuration")
	}
	deadline, stop := context.WithTimeout(parent, 5*time.Minute)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)
	span := id(8)
	f, err := os.OpenFile(filepath.Join(os.Getenv("PARROT_AUDIT"), span+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	j := &journal{file: f, trace: os.Getenv("PARROT_SESSION"), span: span, remaining: 8 << 20}
	if err := j.record("start", argv); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", cid}, argv...)...)
	cmd.Stdin = stdin
	if len(argv) > 0 && argv[0] == "codex-exec-server" {
		// Native executor requests, including commands, travel over stdin.
		cmd.Stdin = io.TeeReader(os.Stdin, recordedStream{j, "stdin", io.Discard, cancel})
		stopRead := context.AfterFunc(ctx, func() { os.Stdin.Close() })
		defer stopRead()
	}
	cmd.Stdout = recordedStream{j, "stdout", stdout, cancel}
	cmd.Stderr = recordedStream{j, "stderr", stderr, cancel}
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if cause := context.Cause(ctx); cause != nil {
		// Killing docker exec alone can leave a guest process running.
		err = errors.Join(cause, remove(cid))
	}
	result := "ok"
	if err != nil {
		result = err.Error()
	}
	if logErr := j.record("end", result); logErr != nil {
		return fmt.Errorf("finalize audit: %w", errors.Join(logErr, remove(cid)))
	}
	return err
}
