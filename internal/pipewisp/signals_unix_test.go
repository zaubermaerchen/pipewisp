//go:build !windows

package pipewisp

// This file tests Unix signal exit status, forwarded byte counts, and broken pipes.

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSubprocessSignalsRunShutdownOnce(t *testing.T) {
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
			ready := filepath.Join(directory, "ready.marker")
			marker := filepath.Join(directory, "shutdown.marker")
			onCommand := "printf ready > " + unixQuote(ready)
			shutdownCommand := "printf x >> " + unixQuote(marker)

			cmd := exec.Command(binary, "--on-ready", onCommand, "--on-shutdown", shutdownCommand)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatalf("StdinPipe() error = %v", err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			defer stdin.Close()

			waitForMarker(t, ready)
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatalf("Signal(%v) error = %v", tt.signal, err)
			}

			requireSignaledBy(t, cmd, tt.signal, &stderr)
			contents, err := os.ReadFile(marker)
			if err != nil {
				t.Fatalf("ReadFile(marker) error = %v; stderr = %q", err, stderr.String())
			}
			if got, want := string(contents), "x"; got != want {
				t.Fatalf("shutdown marker = %q, want exactly one invocation %q", got, want)
			}
		})
	}
}

func TestSubprocessSignalStatusWinsShutdownFailure(t *testing.T) {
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
			ready := filepath.Join(t.TempDir(), "ready.marker")
			onCommand := "printf ready > " + unixQuote(ready)
			cmd := exec.Command(binary, "--on-ready", onCommand, "--on-shutdown", "exit 7")
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatalf("StdinPipe() error = %v", err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			defer stdin.Close()

			waitForMarker(t, ready)
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatalf("Signal(%v) error = %v", tt.signal, err)
			}

			requireSignaledBy(t, cmd, tt.signal, &stderr)
			if !strings.Contains(stderr.String(), "pipewisp: on-shutdown hook failed:") {
				t.Fatalf("stderr = %q, want shutdown failure diagnostic", stderr.String())
			}
		})
	}
}

func TestSubprocessSIGHUPDuringActiveCopyPreservesWrittenBytes(t *testing.T) {
	binary := buildPipewispBinary(t)
	marker := filepath.Join(t.TempDir(), "shutdown.marker")
	cmd := exec.Command(binary, "--on-shutdown", "printf x >> "+unixQuote(marker))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe() error = %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe() error = %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	inputDone := make(chan error, 1)
	defer func() {
		_ = stdin.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = stdout.Close()
			_ = cmd.Wait()
		}
	}()

	const (
		payloadSize = 8 << 20
		prefixSize  = 4 << 10
	)
	payload := bytes.Repeat([]byte("pipewisp-active-copy-"), payloadSize/len("pipewisp-active-copy-")+1)[:payloadSize]
	go func() {
		_, writeErr := stdin.Write(payload)
		inputDone <- writeErr
	}()

	prefix := make([]byte, prefixSize)
	prefixRead := make(chan error, 1)
	go func() {
		_, readErr := io.ReadFull(stdout, prefix)
		prefixRead <- readErr
	}()
	select {
	case err := <-prefixRead:
		if err != nil {
			t.Fatalf("ReadFull(stdout) error = %v", err)
		}
	case <-time.After(subprocessTimeout):
		_ = cmd.Process.Kill()
		_ = stdout.Close()
		_ = stdin.Close()
		<-inputDone
		_ = cmd.Wait()
		t.Fatal("stdout prefix was not produced before timeout")
	}
	select {
	case err := <-inputDone:
		t.Fatalf("input writer completed before signal: %v", err)
	default:
	}
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatalf("Signal(SIGHUP) error = %v", err)
	}

	var output bytes.Buffer
	output.Write(prefix)
	if _, err := io.Copy(&output, stdout); err != nil {
		t.Fatalf("io.Copy(stdout) error = %v", err)
	}
	requireSignaledBy(t, cmd, syscall.SIGHUP, &stderr)
	select {
	case err := <-inputDone:
		if err == nil {
			t.Fatal("input writer completed successfully after interrupted copy")
		}
	case <-time.After(subprocessTimeout):
		t.Fatal("input writer did not finish after SIGHUP")
	}
	got := output.Bytes()
	if len(got) == 0 {
		t.Fatal("stdout is empty, want successfully written prefix")
	}
	if len(got) >= len(payload) {
		t.Fatalf("stdout bytes = %d, want less than input payload %d after in-flight signal", len(got), len(payload))
	}
	if !bytes.Equal(got, payload[:len(got)]) {
		t.Fatalf("stdout is not an input prefix: got first bytes %q, want %q", got[:min(len(got), 32)], payload[:min(len(got), 32)])
	}
	if markerContents := readMarker(t, marker); markerContents != "x" {
		t.Fatalf("shutdown marker = %q, want exactly one invocation", markerContents)
	}
}

func TestSubprocessSIGHUPPublishesShutdownContext(t *testing.T) {
	binary := buildPipewispBinary(t)
	directory := t.TempDir()
	ready := filepath.Join(directory, "ready.marker")
	contextMarker := filepath.Join(directory, "context.marker")
	onReady := "printf ready > " + unixQuote(ready)
	onShutdown := "printf '%s:%s' \"$PIPEWISP_EVENT\" \"$PIPEWISP_REASON\" > " + unixQuote(contextMarker)
	cmd := exec.Command(binary, "--verbose", "--on-ready", onReady, "--on-shutdown", onShutdown)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe() error = %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer stdin.Close()

	waitForMarker(t, ready)
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatalf("Signal(SIGHUP) error = %v", err)
	}
	requireSignaledBy(t, cmd, syscall.SIGHUP, &stderr)
	if got, want := readMarker(t, contextMarker), "shutdown:signal"; got != want {
		t.Fatalf("shutdown context = %q, want %q", got, want)
	}
	if !strings.Contains(stderr.String(), "type=event event=shutdown reason=signal") {
		t.Fatalf("stderr = %q, want verbose signal shutdown event", stderr.String())
	}
}

func TestSubprocessSignalShutdownCountsForwardedBytes(t *testing.T) {
	binary := buildPipewispBinary(t)
	tests := []struct {
		name string
		args []string
	}{
		{name: "plain"},
		{name: "verbose", args: []string{"--verbose"}},
		{name: "idle", args: []string{"--idle", "1h", "--verbose"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "shutdown.marker")
			shutdown := "printf '%s:%s:%s' \"$PIPEWISP_EVENT\" \"$PIPEWISP_REASON\" \"$PIPEWISP_BYTES\" > " + unixQuote(marker)
			args := append([]string{"--on-shutdown", shutdown}, test.args...)
			ctx, cancel := context.WithTimeout(context.Background(), subprocessTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdout.Close()
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			const payload = "forwarded"
			for range 2 {
				if _, err := io.WriteString(stdin, payload); err != nil {
					t.Fatal(err)
				}
				output := make([]byte, len(payload))
				if _, err := io.ReadFull(stdout, output); err != nil {
					t.Fatalf("ReadFull(stdout) error = %v", err)
				}
				if got := string(output); got != payload {
					t.Fatalf("stdout = %q, want %q", got, payload)
				}
			}
			// Observing the second output establishes that the first Write and
			// count update finished. The second Write may still be returning when
			// the signal freezes the context, so either completed-write count is valid.
			if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
				t.Fatal(err)
			}
			requireSignaledBy(t, cmd, syscall.SIGHUP, &stderr)
			context := readMarker(t, marker)
			countText, ok := strings.CutPrefix(context, "shutdown:signal:")
			count, err := strconv.Atoi(countText)
			if !ok || err != nil || count < len(payload) || count > 2*len(payload) {
				t.Fatalf("shutdown context = %q, want signal shutdown with %d..%d bytes", context, len(payload), 2*len(payload))
			}
			if len(test.args) > 0 && !strings.Contains(stderr.String(), "type=event event=shutdown reason=signal bytes="+countText+" ") {
				t.Fatalf("stderr = %q, want verbose shutdown bytes=%d", stderr.String(), count)
			}
		})
	}
}

func TestSubprocessHookSIGPIPEUsesDefaultDisposition(t *testing.T) {
	binary := buildPipewispBinary(t)
	cmd := exec.Command(binary, "--on-ready", "kill -PIPE $$; echo survived")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	if got := processExitCode(t, cmd); got == 0 {
		t.Fatalf("process exit code = %d, want hook failure; stderr = %q", got, stderr.String())
	}
	if strings.Contains(stdout.String(), "survived") || strings.Contains(stderr.String(), "survived") {
		t.Fatalf("hook continued after SIGPIPE: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestSubprocessBrokenPipeIsSuccessfulAndSilent(t *testing.T) {
	binary := buildPipewispBinary(t)
	marker := filepath.Join(t.TempDir(), "shutdown.marker")
	shutdownCommand := "printf x >> " + unixQuote(marker)
	cmd := exec.Command(binary, "--on-shutdown", shutdownCommand)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe() error = %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe() error = %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	_ = stdout.Close()

	writeDone := make(chan error, 1)
	go func() {
		_, writeErr := stdin.Write(bytes.Repeat([]byte("x"), 4<<20))
		_ = stdin.Close()
		writeDone <- writeErr
	}()

	if got := processExitCode(t, cmd); got != 0 {
		t.Fatalf("process exit code = %d, want 0; stderr = %q", got, stderr.String())
	}
	select {
	case <-writeDone:
	case <-time.After(subprocessTimeout):
		t.Fatal("stdin writer did not finish before timeout")
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, broken pipe should be silent", stderr.String())
	}
	contents, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("ReadFile(marker) error = %v", err)
	}
	if got, want := string(contents), "x"; got != want {
		t.Fatalf("shutdown marker = %q, want exactly one invocation %q", got, want)
	}
}
