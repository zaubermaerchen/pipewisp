//go:build !windows

package pipewisp

// This file tests Unix termination during ready, first-data, and shutdown hooks.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSubprocessSignalDuringReadySkipsCopy(t *testing.T) {
	tests := []struct {
		name   string
		signal os.Signal
	}{
		{name: "interrupt", signal: os.Interrupt},
		{name: "terminate", signal: syscall.SIGTERM},
		{name: "hangup", signal: syscall.SIGHUP},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			binary := buildPipewispBinary(t)
			directory := t.TempDir()
			ready := filepath.Join(directory, "ready.started")
			done := filepath.Join(directory, "ready.done")
			shutdownMarker := filepath.Join(directory, "shutdown.marker")
			onCommand := "printf started > " + unixQuote(ready) + "; sleep 1; printf done > " + unixQuote(done)
			shutdownCommand := "printf x >> " + unixQuote(shutdownMarker)

			cmd := exec.Command(binary, "--hook-timeout", "5s", "--on-ready", onCommand, "--on-shutdown", shutdownCommand)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}

			waitForMarker(t, ready)
			signaledAt := time.Now()
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatalf("Signal(%v) error = %v", tt.signal, err)
			}

			requireSignaledBy(t, cmd, tt.signal, &stderr)
			if elapsed := time.Since(signaledAt); elapsed >= 2*time.Second {
				t.Fatalf("signal cleanup took %s, want less than configured hook timeout", elapsed)
			}
			if strings.Contains(stderr.String(), "timed out") {
				t.Fatalf("stderr = %q, signal interruption must not be reported as timeout", stderr.String())
			}
			if got, want := stdout.String(), ""; got != want {
				t.Fatalf("stdout = %q, want copy skipped", got)
			}
			if _, err := os.Stat(done); !os.IsNotExist(err) {
				t.Fatalf("ready completion marker exists after signal: err = %v", err)
			}
			if got, want := readMarker(t, shutdownMarker), "x"; got != want {
				t.Fatalf("shutdown marker = %q, want exactly one invocation %q", got, want)
			}
		})
	}
}

func TestSubprocessSignalDuringReadyFailureRunsShutdownOnce(t *testing.T) {
	tests := []struct {
		name   string
		signal os.Signal
	}{
		{name: "interrupt", signal: os.Interrupt},
		{name: "terminate", signal: syscall.SIGTERM},
		{name: "hangup", signal: syscall.SIGHUP},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			binary := buildPipewispBinary(t)
			directory := t.TempDir()
			ready := filepath.Join(directory, "ready.started")
			shutdownMarker := filepath.Join(directory, "shutdown.marker")
			onCommand := "printf started > " + unixQuote(ready) + "; sleep 1; exit 7"
			shutdownCommand := "printf x >> " + unixQuote(shutdownMarker)

			cmd := exec.Command(binary, "--on-ready", onCommand, "--on-shutdown", shutdownCommand)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}

			waitForMarker(t, ready)
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatalf("Signal(%v) error = %v", tt.signal, err)
			}

			requireSignaledBy(t, cmd, tt.signal, &stderr)
			if got, want := readMarker(t, shutdownMarker), "x"; got != want {
				t.Fatalf("shutdown marker = %q, want exactly one invocation %q", got, want)
			}
		})
	}
}

func TestSubprocessSignalDuringFirstDataHookWaitsBeforeShutdown(t *testing.T) {
	for _, tt := range []struct {
		name   string
		signal os.Signal
	}{
		{name: "terminate", signal: syscall.SIGTERM},
		{name: "hangup", signal: syscall.SIGHUP},
	} {
		t.Run(tt.name, func(t *testing.T) {
			binary := buildPipewispBinary(t)
			directory := t.TempDir()
			started := filepath.Join(directory, "first.started")
			done := filepath.Join(directory, "first.done")
			events := filepath.Join(directory, "events")
			onFirstDataCommand := "printf started > " + unixQuote(started) + "; sleep 1; printf done > " + unixQuote(done) + "; printf first >> " + unixQuote(events)
			shutdownCommand := "printf shutdown >> " + unixQuote(events)

			cmd := exec.Command(binary, "--on-first-data", onFirstDataCommand, "--on-shutdown", shutdownCommand)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatalf("StdinPipe() error = %v", err)
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			defer stdin.Close()

			if _, err := stdin.Write([]byte("input")); err != nil {
				t.Fatalf("stdin.Write() error = %v", err)
			}
			waitForMarker(t, started)
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatalf("Signal(%v) error = %v", tt.signal, err)
			}

			requireSignaledBy(t, cmd, tt.signal, &stderr)
			if _, err := os.Stat(done); !os.IsNotExist(err) {
				t.Fatalf("first-data completion marker exists after signal: err = %v", err)
			}
			if got, want := readMarker(t, events), "shutdown"; got != want {
				t.Fatalf("first-data/shutdown markers = %q, want %q", got, want)
			}
		})
	}
}

func TestSubprocessVerboseSignalWaitsForFirstDataDiagnosticsBeforeShutdownEvent(t *testing.T) {
	for _, tt := range []struct {
		name      string
		signal    os.Signal
		canonical string
	}{
		{name: "terminate", signal: syscall.SIGTERM, canonical: "SIGTERM"},
		{name: "hangup", signal: syscall.SIGHUP, canonical: "SIGHUP"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			binary := buildPipewispBinary(t)
			directory := t.TempDir()
			started := filepath.Join(directory, "first.started")
			onFirstDataCommand := "printf hook-output; printf started > " + unixQuote(started) + "; sleep 1; exit 7"

			cmd := exec.Command(binary, "--verbose", "--on-first-data", onFirstDataCommand, "--on-shutdown", "true")
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatalf("StdinPipe() error = %v", err)
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			defer stdin.Close()

			if _, err := stdin.Write([]byte("input")); err != nil {
				t.Fatalf("stdin.Write() error = %v", err)
			}
			waitForMarker(t, started)
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatalf("Signal(%v) error = %v", tt.signal, err)
			}

			requireSignaledBy(t, cmd, tt.signal, &stderr)
			got := stderr.String()
			hookOutput := strings.Index(got, "hook-output")
			firstDataTerminal := strings.Index(got, "type=hook event=first-data state=interrupted signal="+tt.canonical)
			firstDataFailure := strings.Index(got, "pipewisp: on-first-data hook failed:")
			shutdownEvent := strings.Index(got, "type=event event=shutdown reason=signal")
			if hookOutput < 0 || firstDataTerminal < 0 || firstDataFailure < 0 || shutdownEvent < 0 {
				t.Fatalf("stderr = %q, missing first-data terminal/failure or shutdown event", got)
			}
			if hookOutput > shutdownEvent || firstDataTerminal > shutdownEvent || firstDataFailure > shutdownEvent {
				t.Fatalf("stderr = %q, first-data diagnostics must precede shutdown event", got)
			}
		})
	}
}

func TestSubprocessSignalDuringShutdownAfterEOF(t *testing.T) {
	tests := []struct {
		name   string
		signal os.Signal
	}{
		{name: "interrupt", signal: os.Interrupt},
		{name: "terminate", signal: syscall.SIGTERM},
		{name: "hangup", signal: syscall.SIGHUP},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			binary := buildPipewispBinary(t)
			directory := t.TempDir()
			started := filepath.Join(directory, "shutdown.started")
			done := filepath.Join(directory, "shutdown.done")
			shutdownCommand := "printf started >> " + unixQuote(started) + "; sleep 1; printf done > " + unixQuote(done)

			cmd := exec.Command(binary, "--on-shutdown", shutdownCommand)
			cmd.Stdin = strings.NewReader("")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}

			waitForMarker(t, started)
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatalf("Signal(%v) error = %v", tt.signal, err)
			}

			requireSignaledBy(t, cmd, tt.signal, &stderr)
			if got, want := readMarker(t, started), "started"; got != want {
				t.Fatalf("shutdown start marker = %q, want exactly one invocation %q", got, want)
			}
			if _, err := os.Stat(done); !os.IsNotExist(err) {
				t.Fatalf("shutdown completion marker exists after signal: err = %v", err)
			}
		})
	}
}

func TestSubprocessShutdownTimeoutPreservesEOFReason(t *testing.T) {
	binary := buildPipewispBinary(t)
	cmd := exec.Command(binary, "--verbose", "--hook-timeout", "20ms", "--on-shutdown", "sleep 1")
	cmd.Stdin = strings.NewReader("")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	startedAt := time.Now()
	if got := processExitCode(t, cmd); got != 1 {
		t.Fatalf("process exit code = %d, want 1; stderr = %q", got, stderr.String())
	}
	if elapsed := time.Since(startedAt); elapsed >= 2*time.Second {
		t.Fatalf("timed-out shutdown hook took %s, want less than 2s", elapsed)
	}
	got := stderr.String()
	if !strings.Contains(got, "type=event event=shutdown reason=eof ") {
		t.Fatalf("stderr = %q, want EOF shutdown record", got)
	}
	if !strings.Contains(got, "type=hook event=shutdown state=timeout ") {
		t.Fatalf("stderr = %q, want shutdown hook timeout record", got)
	}
	if !strings.Contains(got, "pipewisp: on-shutdown hook failed:") || !strings.Contains(got, "timed out") {
		t.Fatalf("stderr = %q, want shutdown timeout diagnostic", got)
	}
}
