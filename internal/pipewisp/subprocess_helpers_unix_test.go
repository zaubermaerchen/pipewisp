//go:build !windows

package pipewisp

// This file shares Unix subprocess setup, marker waits, and exit status checks.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

const subprocessTimeout = 60 * time.Second

func waitForMarker(t *testing.T, path string) {
	t.Helper()
	deadline := time.NewTimer(subprocessTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("marker %q was not created before timeout", path)
		}
	}
}

func readMarker(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", path, err)
	}
	return string(contents)
}

func buildPipewispBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "pipewisp")
	ctx, cancel := context.WithTimeout(context.Background(), subprocessTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/pipewisp")
	command.Dir = filepath.Join(filepath.Dir(sourceFile(t)), "..", "..")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("go build error = %v; output = %s", err, output)
	}
	return binary
}

func sourceFile(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime caller unavailable")
	}
	return file
}

func processExitCode(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	return processWaitStatus(t, cmd).ExitStatus()
}

// processWaitStatus waits for cmd and returns its raw wait status, so a death
// by signal is told apart from an exit code (ExitStatus is -1 when signaled).
func processWaitStatus(t *testing.T, cmd *exec.Cmd) syscall.WaitStatus {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exitErr *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &exitErr):
		default:
			t.Fatalf("Wait() error = %v", err)
		}
		return cmd.ProcessState.Sys().(syscall.WaitStatus)
	case <-time.After(subprocessTimeout):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("process did not exit before timeout")
		return 0
	}
}

// requireSignaledBy checks that the parent observes a termination by sig, not
// an exit(128+n), which is what a re-raise (SPEC §8.2, Q-2) changes.
func requireSignaledBy(t *testing.T, cmd *exec.Cmd, sig os.Signal, stderr fmt.Stringer) {
	t.Helper()
	status := processWaitStatus(t, cmd)
	if !status.Signaled() || status.Signal() != sig.(syscall.Signal) {
		captured := ""
		if stderr != nil {
			// Read only after Wait, which finishes the copy into the buffer.
			captured = stderr.String()
		}
		t.Fatalf("wait status = %v (signaled=%v signal=%v exit=%d), want terminated by %v; stderr = %q",
			status, status.Signaled(), status.Signal(), status.ExitStatus(), sig, captured)
	}
}
