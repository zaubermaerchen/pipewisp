package pipewisp

// This file verifies bounded hook execution and independent timeout windows.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHookTimeoutStopsProcessAndReportsFailure(t *testing.T) {
	directory := t.TempDir()
	marker := filepath.Join(directory, "completed")
	command := hookSleepCommand(1*time.Second) + hookMarkerCommand(marker)
	config := options{
		onReady:        command,
		onReadySet:     true,
		hookTimeout:    20 * time.Millisecond,
		hookTimeoutSet: true,
	}
	var output bytes.Buffer
	var diagnostics bytes.Buffer
	started := time.Now()
	if got := runWithOptions(config, strings.NewReader("input"), &output, &diagnostics); got != 1 {
		t.Fatalf("runWithOptions() exit code = %d, want 1; diagnostics = %q", got, diagnostics.String())
	}
	if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
		t.Fatalf("timed-out hook took %s, want less than 500ms", elapsed)
	}
	if got := output.String(); got != "" {
		t.Fatalf("output = %q, want empty after ready hook failure", got)
	}
	if got := diagnostics.String(); !strings.Contains(got, "pipewisp: on-ready hook failed:") || !strings.Contains(got, "timed out") {
		t.Fatalf("diagnostics = %q, want hook failure and timeout", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("completion marker exists after timeout: err = %v", err)
	}
}

func TestHookTimeoutWindowIsIndependentForEachInvocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fractional sleep uses POSIX shell commands")
	}

	config := options{
		verbose:        true,
		idle:           5 * time.Millisecond,
		idleSet:        true,
		onIdle:         "sleep 0.3",
		onIdleSet:      true,
		onResume:       "sleep 0.3",
		onResumeSet:    true,
		hookTimeout:    500 * time.Millisecond,
		hookTimeoutSet: true,
	}
	status, _, diagnostics := runWithInputReleasedAfterHookEvent(t, config, "type=hook event=idle state=exit exit_code=0 ")
	if status != 0 {
		t.Fatalf("runWithOptions() exit code = %d, want 0; diagnostics = %q", status, diagnostics)
	}
	if !strings.Contains(diagnostics, "type=hook event=resume state=exit exit_code=0 ") {
		t.Fatalf("diagnostics = %q, want successful resume hook", diagnostics)
	}
}

func TestFirstDataHookTimeoutPreservesFirstChunkAndRunsShutdown(t *testing.T) {
	var output bytes.Buffer
	var diagnostics bytes.Buffer
	config := options{
		onFirstData:    hookSleepCommand(time.Second),
		onFirstDataSet: true,
		onShutdown:     hookOutputCommand("shutdown"),
		onShutdownSet:  true,
		hookTimeout:    20 * time.Millisecond,
		hookTimeoutSet: true,
	}
	input := &shortReadReader{chunks: [][]byte{[]byte("first"), []byte("later")}}
	if got := runWithOptions(config, input, &output, &diagnostics); got != 1 {
		t.Fatalf("runWithOptions() exit code = %d, want 1; diagnostics = %q", got, diagnostics.String())
	}
	if got, want := output.String(), "first"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
	if got := diagnostics.String(); !strings.Contains(got, "on-first-data hook failed") || !strings.Contains(got, "timed out") || !strings.Contains(got, "shutdown") {
		t.Fatalf("diagnostics = %q, want first-data timeout and shutdown output", got)
	}
}

func TestIdleHookTimeoutContinuesCopyAndRunsShutdown(t *testing.T) {
	config := options{
		verbose:        true,
		idle:           5 * time.Millisecond,
		idleSet:        true,
		onIdle:         hookSleepCommand(10 * time.Second),
		onIdleSet:      true,
		onShutdown:     hookOutputCommand("shutdown-output"),
		onShutdownSet:  true,
		hookTimeout:    500 * time.Millisecond,
		hookTimeoutSet: true,
	}
	status, output, diagnostics := runWithInputReleasedAfterHookEvent(t, config, "type=hook event=idle state=timeout ")
	if status != 1 {
		t.Fatalf("runWithOptions() exit code = %d, want 1; diagnostics = %q", status, diagnostics)
	}
	if got, want := output, "ab"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
	if !strings.Contains(diagnostics, "on-idle hook failed") || !strings.Contains(diagnostics, "timed out") || !strings.Contains(diagnostics, "shutdown-output") {
		t.Fatalf("diagnostics = %q, want idle timeout and shutdown output", diagnostics)
	}
}

func TestShutdownHookTimeoutReportsFailure(t *testing.T) {
	var output bytes.Buffer
	var diagnostics bytes.Buffer
	config := options{
		onShutdown:     hookSleepCommand(time.Second),
		onShutdownSet:  true,
		hookTimeout:    20 * time.Millisecond,
		hookTimeoutSet: true,
	}
	if got := runWithOptions(config, strings.NewReader("input"), &output, &diagnostics); got != 1 {
		t.Fatalf("runWithOptions() exit code = %d, want 1; diagnostics = %q", got, diagnostics.String())
	}
	if got := diagnostics.String(); !strings.Contains(got, "pipewisp: on-shutdown hook failed:") || !strings.Contains(got, "timed out") {
		t.Fatalf("diagnostics = %q, want shutdown timeout", got)
	}
}

func TestHookPreservesLargeTrailingStdoutAndStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dd is not available on Windows")
	}

	const chunkSize = 128 * 1024
	command := "dd if=/dev/zero bs=" + strconv.Itoa(chunkSize) + " count=1 2>/dev/null; dd if=/dev/zero bs=" + strconv.Itoa(chunkSize) + " count=1 1>&2 2>/dev/null"
	var diagnostics bytes.Buffer
	if status := runWithOptions(options{onReady: command, onReadySet: true}, strings.NewReader(""), io.Discard, &diagnostics); status != 0 {
		t.Fatalf("runWithOptions() status = %d; diagnostics length = %d", status, diagnostics.Len())
	}
	if got, want := diagnostics.Len(), 2*chunkSize; got != want {
		t.Fatalf("diagnostics length = %d, want %d", got, want)
	}
	for index, value := range diagnostics.Bytes() {
		if value != 0 {
			t.Fatalf("diagnostics[%d] = %d, want zero byte", index, value)
		}
	}
}

func TestHookReturnsAfterShellExitWhenDescendantKeepsOutputOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("background shell process test uses POSIX syntax")
	}

	var diagnostics bytes.Buffer
	started := time.Now()
	if status := runWithOptions(options{onReady: "sleep 2 &", onReadySet: true}, strings.NewReader(""), io.Discard, &diagnostics); status != 0 {
		t.Fatalf("runWithOptions() status = %d", status)
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("runWithOptions() took %s, want direct shell completion without descendant drain", elapsed)
	}
}

func runWithInputReleasedAfterHookEvent(t *testing.T, config options, event string) (int, string, string) {
	t.Helper()
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	release := sync.OnceFunc(input.releaseSecond)
	var output, diagnostics bytes.Buffer
	diagnosticWriter := writerFunc(func(p []byte) (int, error) {
		n, err := diagnostics.Write(p)
		if strings.Contains(string(p), event) {
			release()
		}
		return n, err
	})
	done := make(chan int, 1)
	go func() {
		defer close(done)
		done <- runWithOptions(config, input, &output, diagnosticWriter)
	}()
	defer func() {
		release()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("runWithOptions() did not finish during cleanup")
		}
	}()
	select {
	case <-input.secondReady:
	case <-time.After(5 * time.Second):
		t.Fatalf("did not observe event containing %q", event)
	}
	select {
	case status := <-done:
		return status, output.String(), diagnostics.String()
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
		return 0, "", ""
	}
}

func hookSleepCommand(duration time.Duration) string {
	if runtime.GOOS == "windows" {
		// ping provides a shell-independent delay on the Windows CI image.
		count := int(duration/time.Second) + 2
		return "ping -n " + strconv.Itoa(count) + " 127.0.0.1 >NUL"
	}
	return "sleep " + duration.String()
}

func hookMarkerCommand(path string) string {
	if runtime.GOOS == "windows" {
		return " & echo done > " + path
	}
	// A group kill can interrupt sleep before the shell itself stops.
	// Only a successful wait should leave a completion marker.
	return " && printf done > " + unixQuote(path)
}

func hookStartMarkerCommand(path string) string {
	if runtime.GOOS == "windows" {
		return "echo started > " + path + " & "
	}
	return "printf started > " + unixQuote(path) + "; "
}

func waitForHookFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("file %q was not created", path)
		}
	}
}
