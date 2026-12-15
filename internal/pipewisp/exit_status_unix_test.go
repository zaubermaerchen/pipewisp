//go:build !windows

package pipewisp

// This file verifies, in subprocesses of the real binary, that pre-start errors
// exit 2 without touching stdin or stdout, that meta options survive a closed
// stdout, and that --help takes precedence over invalid arguments.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// closedPipeWriter returns a pipe write end whose read end is already closed,
// so any write to it fails with EPIPE.
func closedPipeWriter(t *testing.T) *os.File {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	return writer
}

func captureFile(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func fileContents(t *testing.T, f *os.File) string {
	t.Helper()
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// runBinaryStatus runs the built binary with the given standard streams and
// returns its wait status, so a signal death is told apart from an exit code.
func runBinaryStatus(t *testing.T, binary string, args []string, stdin, stdout, stderr *os.File) syscall.WaitStatus {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(subprocessTimeout):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("pipewisp did not exit")
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}
	return cmd.ProcessState.Sys().(syscall.WaitStatus)
}

func assertExitStatus(t *testing.T, status syscall.WaitStatus, want int) {
	t.Helper()
	if status.Signaled() {
		t.Fatalf("killed by signal %v, want exit %d", status.Signal(), want)
	}
	if !status.Exited() || status.ExitStatus() != want {
		t.Fatalf("status = %v, want exit %d", status, want)
	}
}

// unreadStdin returns a pipe read end holding payload, so the test can check
// afterwards that the child did not consume it.
func unreadStdin(t *testing.T, payload string) *os.File {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	if _, err := writer.WriteString(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return reader
}

func assertStdinUnread(t *testing.T, stdin *os.File, payload string) {
	t.Helper()
	data, err := io.ReadAll(stdin)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != payload {
		t.Fatalf("stdin remaining = %q, want %q (child read stdin)", data, payload)
	}
}

func TestSubprocessPreStartErrorsExitTwo(t *testing.T) {
	binary := buildPipewispBinary(t)
	const payload = "must stay unread\n"
	for _, tt := range []struct {
		name string
		args []string
	}{
		{"unknown option", []string{"--bogus"}},
		{"positional", []string{"file"}},
		{"idle zero", []string{"--idle=0"}},
		{"idle missing value", []string{"--idle"}},
		{"idle without observation", []string{"--idle=1s"}},
		{"empty name", []string{"--name="}},
		{"empty command", []string{"--on-ready="}},
		{"duplicate option", []string{"--verbose", "--verbose"}},
		{"events-fd not a number", []string{"--events-fd=abc"}},
		{"events-fd missing value", []string{"--events-fd"}},
		{"events-fd too small", []string{"--events-fd=2"}},
		{"events-fd closed descriptor", []string{"--events-fd=999"}},
		{"version combined", []string{"--version", "--verbose"}},
		{"describe combined", []string{"--describe", "--verbose"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdin, stdout, stderr := unreadStdin(t, payload), captureFile(t, "stdout"), captureFile(t, "stderr")
			assertExitStatus(t, runBinaryStatus(t, binary, tt.args, stdin, stdout, stderr), 2)
			if got := fileContents(t, stdout); got != "" {
				t.Fatalf("stdout = %q, want empty", got)
			}
			if got := fileContents(t, stderr); !strings.HasPrefix(got, "pipewisp: ") {
				t.Fatalf("stderr = %q, want a diagnostic", got)
			}
			assertStdinUnread(t, stdin, payload)
		})
	}
}

func TestSubprocessPreStartErrorWithClosedStderrExitsTwo(t *testing.T) {
	binary := buildPipewispBinary(t)
	for _, args := range [][]string{{"--bogus"}, {"--idle=0"}, {"--events-fd=999"}, {"--name=relay", "--events-fd=999"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			stdout := captureFile(t, "stdout")
			status := runBinaryStatus(t, binary, args, unreadStdin(t, "x"), stdout, closedPipeWriter(t))
			assertExitStatus(t, status, 2)
			if got := fileContents(t, stdout); got != "" {
				t.Fatalf("stdout = %q, want empty", got)
			}
		})
	}
}

func TestSubprocessMetaOptionWithClosedStdoutExitsZero(t *testing.T) {
	binary := buildPipewispBinary(t)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--version"}, {"--describe"}, {"--help", "--bogus"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			stderr := captureFile(t, "stderr")
			assertExitStatus(t, runBinaryStatus(t, binary, args, unreadStdin(t, "x"), closedPipeWriter(t), stderr), 0)
			if got := fileContents(t, stderr); got != "" {
				t.Fatalf("stderr = %q, want empty", got)
			}
		})
	}
}

func TestSubprocessHelpWithOtherArgumentsExitsZero(t *testing.T) {
	binary := buildPipewispBinary(t)
	for _, args := range [][]string{{"--idle=0", "--help"}, {"--bogus", "-h"}, {"-h", "file"}, {"--events-fd=999", "--help"}, {"--idle", "-h"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			const payload = "x"
			stdin, stdout, stderr := unreadStdin(t, payload), captureFile(t, "stdout"), captureFile(t, "stderr")
			assertExitStatus(t, runBinaryStatus(t, binary, args, stdin, stdout, stderr), 0)
			if got := fileContents(t, stdout); !strings.HasPrefix(got, "Usage:") {
				t.Fatalf("stdout = %q, want usage", got)
			}
			if got := fileContents(t, stderr); got != "" {
				t.Fatalf("stderr = %q, want empty", got)
			}
			assertStdinUnread(t, stdin, payload)
		})
	}
}
