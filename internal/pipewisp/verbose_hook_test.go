package pipewisp

// This file verifies verbose hook records, including their order and process status.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestVerboseHookStartErrorShape(t *testing.T) {
	var diagnostics bytes.Buffer
	r := newVerboseReporter(&diagnostics, true)
	start := time.Now()
	r.hookEnd("ready", start, &hookStartError{err: errors.New("start")})
	if !strings.Contains(diagnostics.String(), "state=error phase=start duration_ms=0") {
		t.Fatalf("diagnostics = %q", diagnostics.String())
	}
}

func TestVerboseHookCompletionErrorWithoutProcessStatus(t *testing.T) {
	boundaryErr := &hookBoundaryStopError{err: errors.New("stop failed")}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"unexpected", errors.New("completion failed")},
		{"boundary stop", boundaryErr},
		{"wrapped without process state", &hookProcessError{err: errors.Join(boundaryErr, errors.New("wait failed"))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var diagnostics bytes.Buffer
			reporter := newVerboseReporter(&diagnostics, true)
			reporter.hookEnd("idle", time.Now().Add(-20*time.Millisecond), tc.err)
			got := diagnostics.String()
			if !strings.HasPrefix(got, "pipewisp: type=hook event=idle state=error phase=completion duration_ms=") || strings.Count(got, "\n") != 1 {
				t.Fatalf("diagnostics = %q, want one completion error record", got)
			}
			if duration := verboseDurationAfter(t, got, 0); duration < 20 {
				t.Fatalf("duration_ms = %d, want at least 20", duration)
			}
		})
	}
}

func TestVerboseHookCompletionErrorPreservesProcessStatus(t *testing.T) {
	for _, code := range []int{0, 7} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			execution, err := startHookExecution("exit "+strconv.Itoa(code), hookContext{}, io.Discard, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer execution.close()
			waitErr := <-execution.waitDone
			cmd := execution.hook
			if cmd.ProcessState == nil || !cmd.ProcessState.Exited() || cmd.ProcessState.ExitCode() != code {
				t.Fatalf("process state = %v; wait error = %v", cmd.ProcessState, waitErr)
			}
			var diagnostics bytes.Buffer
			reporter := newVerboseReporter(&diagnostics, true)
			err = &hookProcessError{
				err:   errors.Join(&hookBoundaryStopError{err: errors.New("stop failed")}, waitErr),
				state: cmd.ProcessState,
			}
			reporter.hookEnd("idle", time.Now(), err)
			want := "pipewisp: type=hook event=idle state=exit exit_code=" + strconv.Itoa(code) + " duration_ms="
			if got := diagnostics.String(); !strings.HasPrefix(got, want) || strings.Count(got, "\n") != 1 {
				t.Fatalf("diagnostics = %q, want one record starting with %q", got, want)
			}
		})
	}
}

func TestCanonicalSignals(t *testing.T) {
	if got := canonicalSignal(os.Interrupt); got != "SIGINT" {
		t.Fatalf("canonicalSignal(interrupt) = %q", got)
	}
}

func TestVerboseIndependentSignalIsExitSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signal command")
	}
	var diagnostics bytes.Buffer
	if status := runWithOptions(options{verbose: true, onReady: "kill -TERM $$", onReadySet: true}, strings.NewReader(""), io.Discard, &diagnostics); status == 0 {
		t.Fatal("signal hook unexpectedly succeeded")
	}
	got := diagnostics.String()
	if !strings.Contains(got, "state=exit signal=SIGTERM") {
		t.Fatalf("diagnostics = %q", got)
	}
	if strings.Contains(got, "state=interrupted") {
		t.Fatalf("independent signal marked interrupted: %q", got)
	}
}

func TestProcessStateKillClassification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signal classification")
	}
	for _, tc := range []struct {
		name, command string
		killed        bool
	}{
		{"normal", "exit 0", false},
		{"independent-term", "kill -TERM $$", false},
		{"kill", "kill -KILL $$", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("/bin/sh", "-c", tc.command)
			_ = cmd.Run()
			if got := processStateKilledByPipewisp(cmd.ProcessState); got != tc.killed {
				t.Fatalf("processStateKilledByPipewisp() = %v, want %v", got, tc.killed)
			}
		})
	}
}

func TestVerboseHookStartIsWrittenBeforeSyncHookStarts(t *testing.T) {
	_, eventsWrite, finishEvents := newEventCapture(t)
	defer finishEvents()

	var output, diagnostics bytes.Buffer
	status := Run([]string{
		"--verbose",
		"--events-fd", strconv.FormatUint(uint64(testEventFD(t, eventsWrite)), 10),
		"--on-ready", hookOutputCommand("sync-hook-output"),
	}, strings.NewReader(""), &output, &diagnostics)
	if status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}
	assertHookStartPrecedesOutput(t, diagnostics.String(), "ready", "sync-hook-output")
}

func TestVerboseHookStartIsWrittenBeforeAsyncHookStarts(t *testing.T) {
	_, eventsWrite, finishEvents := newEventCapture(t)
	defer finishEvents()

	var diagnostics bytes.Buffer
	diagnosticEvents := make(chan string, 16)
	diagnosticOutput := io.MultiWriter(&diagnostics, &eventChannelWriter{label: "diagnostics", events: diagnosticEvents})
	emitter := newEventEmitter(int(testEventFD(t, eventsWrite)), diagnosticOutput)
	if emitter == nil {
		t.Fatal("newEventEmitter() returned nil")
	}
	manager := newAsyncHookManager(newVerboseReporter(diagnosticOutput, true))
	manager.events = emitter
	manager.start("on-idle", hookOutputCommand("async-hook-output"), hookContext{event: "idle"}, 0)
	waitForEvent(t, diagnosticEvents, "async-hook-output")
	manager.stopAndWait()
	emitter.close()

	assertHookStartPrecedesOutput(t, diagnostics.String(), "idle", "async-hook-output")
}

func assertHookStartPrecedesOutput(t *testing.T, diagnostics, event, output string) {
	t.Helper()
	start := strings.Index(diagnostics, "type=hook event="+event+" state=start")
	if start < 0 {
		t.Fatalf("diagnostics = %q, missing hook start", diagnostics)
	}
	outputAt := strings.Index(diagnostics, output)
	if outputAt < 0 {
		t.Fatalf("diagnostics = %q, missing hook output", diagnostics)
	}
	if start > outputAt {
		t.Fatalf("diagnostics = %q, hook start follows hook output", diagnostics)
	}
}

func TestVerboseHookSuccessAndFailureRecordsOutcome(t *testing.T) {
	var diagnostics bytes.Buffer
	if status := runWithOptions(options{verbose: true, onReady: "true", onReadySet: true}, strings.NewReader(""), io.Discard, &diagnostics); status != 0 {
		t.Fatalf("status = %d", status)
	}
	input := &gatedEOFReader{first: []byte("a"), eofReady: make(chan struct{})}
	released := false
	defer func() {
		if !released {
			input.releaseEOF()
		}
	}()
	events := make(chan string, 16)
	completed := make(chan int, 1)
	go func() {
		completed <- runWithOptions(options{verbose: true, idle: time.Millisecond, idleSet: true, onIdle: "false", onIdleSet: true}, input, io.Discard, io.MultiWriter(&diagnostics, &eventChannelWriter{events: events}))
	}()
	waitForEvent(t, events, "type=hook event=idle state=exit exit_code=1")
	input.releaseEOF()
	released = true
	select {
	case status := <-completed:
		if status == 0 {
			t.Fatal("false hook unexpectedly succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	got := diagnostics.String()
	if strings.Count(got, "type=hook event=ready state=start") != 1 || !strings.Contains(got, "type=hook event=ready state=exit exit_code=0") {
		t.Fatalf("success records = %q", got)
	}
	if strings.Count(got, "type=hook event=idle state=start") != 1 || !strings.Contains(got, "type=hook event=idle state=exit exit_code=1") {
		t.Fatalf("failure records = %q", got)
	}
}

func TestVerboseHookTimeoutUsesObservedDurationAndOrdering(t *testing.T) {
	var diagnostics bytes.Buffer
	reporter := newVerboseReporter(&diagnostics, true)
	timeout := 20 * time.Millisecond
	hooks := &hookRunner{opts: options{hookTimeout: timeout}, diagnostics: reporter}
	err := hooks.run("on-idle", hookSleepCommand(time.Second), hookContext{event: "idle"})
	var timeoutErr *hookTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("error = %v, want hookTimeoutError", err)
	}

	got := diagnostics.String()
	startIndex := strings.Index(got, "type=hook event=idle state=start")
	terminalIndex := strings.Index(got, "type=hook event=idle state=timeout duration_ms=")
	failureIndex := strings.Index(got, "pipewisp: on-idle hook failed:")
	if startIndex < 0 || terminalIndex < startIndex || failureIndex < terminalIndex {
		t.Fatalf("diagnostic order = %q", got)
	}
	if strings.Count(got, "type=hook event=idle state=timeout") != 1 {
		t.Fatalf("timeout terminal count in %q", got)
	}
	if duration := verboseDurationAfter(t, got, terminalIndex); duration < timeout.Milliseconds() {
		t.Fatalf("duration_ms = %d, want at least %d", duration, timeout.Milliseconds())
	}
}

func TestVerboseIgnoreHookErrorsDoesNotChangeOutcomeRecord(t *testing.T) {
	var diagnostics bytes.Buffer
	if status := runWithOptions(options{verbose: true, onReady: failingHookCommand("failed"), onReadySet: true, ignoreHookErrors: true}, strings.NewReader(""), io.Discard, &diagnostics); status != 0 {
		t.Fatalf("status = %d", status)
	}
	got := diagnostics.String()
	if !strings.Contains(got, "type=hook event=ready state=exit exit_code=7 duration_ms=") {
		t.Fatalf("diagnostics = %q", got)
	}
	if !strings.Contains(got, "pipewisp: on-ready hook failed:") {
		t.Fatalf("diagnostics = %q, missing existing failure diagnostic", got)
	}
}

func verboseDurationAfter(t *testing.T, diagnostic string, recordIndex int) int64 {
	t.Helper()
	const field = "duration_ms="
	start := strings.Index(diagnostic[recordIndex:], field)
	if start < 0 {
		t.Fatalf("diagnostic = %q, missing duration_ms", diagnostic)
	}
	start += recordIndex + len(field)
	end := start
	for end < len(diagnostic) && diagnostic[end] >= '0' && diagnostic[end] <= '9' {
		end++
	}
	duration, err := strconv.ParseInt(diagnostic[start:end], 10, 64)
	if err != nil {
		t.Fatalf("parse duration from %q: %v", diagnostic[start:end], err)
	}
	return duration
}
