//go:build !windows

package pipewisp

// This file verifies the signal forwarder: the gate learns about a signal
// without anyone consuming the tracker, and stopping the forwarder never loses
// a signal that was already accepted (SPEC §8.4, Q-12).

import (
	"os"
	"os/signal"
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
