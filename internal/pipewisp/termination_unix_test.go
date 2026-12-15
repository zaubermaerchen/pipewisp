//go:build !windows

package pipewisp

// This file verifies the signal forwarder: the gate learns about a signal
// without anyone consuming the tracker, and stopping the forwarder never loses
// a signal that was already accepted (SPEC §8.4, Q-12).

import (
	"bytes"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestForwardSignalsTerminatesGateWithoutConsumer is the purpose of the
// forwarder: nothing reads the tracker, yet a blocked stderr write is released.
func TestForwardSignalsTerminatesGateWithoutConsumer(t *testing.T) {
	// Keep SIGUSR1 handled after the forwarder stops, so a late delivery cannot
	// kill the test process.
	sink := make(chan os.Signal, 1)
	signal.Notify(sink, syscall.SIGUSR1)
	defer signal.Stop(sink)

	gate := newDiagnosticGate(newStallWriter())
	_, stop := forwardSignals(gate, syscall.SIGUSR1)
	defer stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.terminated:
	case <-time.After(failWithin):
		t.Fatal("gate was not terminated by a signal nobody consumed")
	}
}

// TestForwardSignalsStopKeepsSignalLeftInRaw places a signal in the raw
// channel after signal.Stop, where a plain close of the forwarder would
// discard it, and requires the tracker to return it.
func TestForwardSignalsStopKeepsSignalLeftInRaw(t *testing.T) {
	gate := newDiagnosticGate(newStallWriter())
	tracker, stop := forwardSignals(gate, syscall.SIGUSR1)
	defer stop()
	forwardSignalsTestHook = func(raw chan<- os.Signal) { raw <- syscall.SIGUSR1 }
	defer func() { forwardSignalsTestHook = nil }()

	stop()
	if sig := tracker.firstSignal(); sig != syscall.SIGUSR1 {
		t.Fatalf("first signal after stop = %v, want SIGUSR1", sig)
	}
	select {
	case <-gate.terminated:
	default:
		t.Fatal("gate was not terminated for a signal drained at stop")
	}
}

// TestFinishCompletionSeesSignalAfterLastPoll injects the signal at the stop
// that precedes the final decision, so the status must be the signal's.
func TestFinishCompletionSeesSignalAfterLastPoll(t *testing.T) {
	gate := newDiagnosticGate(newStallWriter())
	tracker, stop := forwardSignals(gate, syscall.SIGUSR1)
	defer stop()
	forwardSignalsTestHook = func(raw chan<- os.Signal) { raw <- syscall.SIGTERM }
	defer func() { forwardSignalsTestHook = nil }()

	status := finishCompletionWithTracker(completion{}, nil, nil, tracker)
	if want := signalExitCode(syscall.SIGTERM); status != want {
		t.Fatalf("status = %d, want %d", status, want)
	}
	if sig := tracker.firstSignal(); sig != syscall.SIGTERM {
		t.Fatalf("first signal = %v, want SIGTERM", sig)
	}
}

// TestForwardSignalsRecordsSignalBeforeTerminatingGate pins the order the
// consumer relies on: once a write blocked on the gate is released, the signal
// that released it is already visible to the tracker, so the next hook start
// cannot miss it. Nothing consumes the tracker here.
func TestForwardSignalsRecordsSignalBeforeTerminatingGate(t *testing.T) {
	sink := make(chan os.Signal, 1)
	signal.Notify(sink, syscall.SIGUSR1)
	defer signal.Stop(sink)

	gate := newDiagnosticGate(newStallWriter())
	tracker, stop := forwardSignals(gate, syscall.SIGUSR1)
	defer stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.terminated:
	case <-time.After(failWithin):
		t.Fatal("gate was not terminated")
	}
	if sig := tracker.firstSignal(); sig != syscall.SIGUSR1 {
		t.Fatalf("first signal when the gate was released = %v, want SIGUSR1", sig)
	}
}

// TestHookRunnerSkipsOrdinaryHooksAfterTermination requires a termination that
// has already been recorded to be observed before an ordinary hook starts,
// while the shutdown hook, which runs during cleanup, still runs.
func TestHookRunnerSkipsOrdinaryHooksAfterTermination(t *testing.T) {
	for _, name := range []string{"on-ready", "on-first-data", "on-idle", "on-resume"} {
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "marker")
			tracker := &signalTracker{signals: make(chan os.Signal, 1)}
			tracker.remember(syscall.SIGTERM)
			runner := &hookRunner{diagnostics: io.Discard, tracker: tracker}
			if err := runner.run(name, "printf x > "+unixQuote(marker), hookContext{event: "ready"}); err != nil {
				t.Fatalf("run(%s) error = %v, want nil", name, err)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Fatalf("%s ran after termination had been recorded", name)
			}
		})
	}
	t.Run("on-shutdown", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "marker")
		tracker := &signalTracker{signals: make(chan os.Signal, 1)}
		tracker.remember(syscall.SIGTERM)
		runner := &hookRunner{diagnostics: io.Discard, tracker: tracker}
		if err := runner.run("on-shutdown", "printf x > "+unixQuote(marker), hookContext{event: "shutdown"}); err != nil {
			t.Fatalf("run(on-shutdown) error = %v", err)
		}
		if got := readMarker(t, marker); got != "x" {
			t.Fatalf("shutdown marker = %q, want x", got)
		}
	})
}

// TestReadyHookFailureCollectsSignalInFlight is the early-return regression: a
// signal still in flight when --on-ready fails on its own decides the exit
// status, as it does on the normal path. The failure already excludes
// shutdown (SPEC §6.7), so --on-shutdown must not run because of the signal.
func TestReadyHookFailureCollectsSignalInFlight(t *testing.T) {
	forwardSignalsTestHook = func(raw chan<- os.Signal) { raw <- syscall.SIGTERM }
	defer func() { forwardSignalsTestHook = nil }()

	marker := filepath.Join(t.TempDir(), "shutdown.marker")
	var out, diagnostics bytes.Buffer
	status, sig := runArgs([]string{"--verbose", "--on-ready", "exit 1", "--on-shutdown", "printf x > " + unixQuote(marker)},
		strings.NewReader(""), &out, &diagnostics)
	if status != signalExitCode(syscall.SIGTERM) || sig != syscall.SIGTERM {
		t.Fatalf("runArgs = (%d, %v), want (%d, SIGTERM); stderr = %q", status, sig, signalExitCode(syscall.SIGTERM), diagnostics.String())
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("--on-shutdown ran after --on-ready failed on its own")
	}
	if strings.Contains(diagnostics.String(), "event=shutdown") {
		t.Fatalf("stderr = %q, want no shutdown record after an --on-ready failure", diagnostics.String())
	}
}

// TestHookRunnerSkippedHookLeavesNoRecords requires a hook that is not started
// because of a recorded termination to leave no verbose record and no dry-run
// report (SPEC §8.2, Q-20).
func TestHookRunnerSkippedHookLeavesNoRecords(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		var diagnostics bytes.Buffer
		tracker := &signalTracker{signals: make(chan os.Signal, 1)}
		tracker.remember(syscall.SIGTERM)
		runner := &hookRunner{opts: options{dryRun: dryRun}, diagnostics: newVerboseReporter(&diagnostics, true), tracker: tracker}
		if err := runner.run("on-ready", "true", hookContext{event: "ready"}); err != nil {
			t.Fatalf("run(dryRun=%v) error = %v", dryRun, err)
		}
		if diagnostics.Len() != 0 {
			t.Fatalf("dryRun=%v: diagnostics = %q, want none for a hook that was not started", dryRun, diagnostics.String())
		}
	}
}
