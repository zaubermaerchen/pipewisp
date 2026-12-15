//go:build !windows

package pipewisp

// This file lets process tests run the runtime in a re-executed test binary
// with an unexported test seam installed, which the real binary cannot offer.

import (
	"bytes"
	"io"
	"os"
	"syscall"
	"testing"
)

const (
	testChildModeEnv = "PIPEWISP_TEST_CHILD_MODE"
	// testChildEventWrite runs as a hook and tries to write to the caller's
	// event descriptor, reporting the outcome in a file named by the environment.
	testChildEventWrite = "event-write"
	// testChildStalledReady runs Main and reports, on descriptor 3, the first
	// stderr write the runtime issues. With --verbose that write is the ready
	// record.
	testChildStalledReady = "stalled-ready"
	// testChildStalledHookStart runs Main and, on the verbose record that
	// announces a hook start (state=start), reports it on descriptor 3 and
	// holds that write until the gate has seen a termination signal. It places
	// the signal inside the write that precedes the start attempt.
	testChildStalledHookStart = "stalled-hook-start"
	// testChildDelayedForward runs Main and holds the forwarder, after it has
	// recorded a signal and before it sends the forwarded copy, until
	// descriptor 3 reaches EOF. It places the copy after a consumer has
	// already observed the recorded signal.
	testChildDelayedForward = "delayed-forward"
	// testChildSecondSignalAfterStop runs Main and, right after the forwarder
	// stops listening, delivers SIGTERM to the process. It places a second
	// termination signal in the window between the unsubscribe and the
	// re-raise of the first one.
	testChildSecondSignalAfterStop = "second-signal-after-stop"
	// testChildMarkerEnv names the file that the second-signal child creates
	// just before it sends the signal, so the parent can tell that the
	// injection point ran.
	testChildMarkerEnv = "PIPEWISP_TEST_CHILD_MARKER"
)

func TestMain(m *testing.M) {
	var notify *os.File
	switch os.Getenv(testChildModeEnv) {
	case testChildEventWrite:
		eventWriteChild()
	case testChildStalledReady:
		notify = os.NewFile(3, "write-issued")
		diagnosticWriteTestHook = func(_ *diagnosticGate, _ []byte) {
			// Only the first write matters, and the hook must not block the
			// write path, so a failed or repeated notification is ignored.
			if notify != nil {
				_, _ = notify.Write([]byte{'w'})
				_ = notify.Close()
				notify = nil
			}
		}
	case testChildStalledHookStart:
		notify = os.NewFile(3, "write-issued")
		diagnosticWriteTestHook = func(gate *diagnosticGate, p []byte) {
			if notify == nil || !bytes.Contains(p, []byte("state=start")) {
				return
			}
			_, _ = notify.Write([]byte{'w'})
			_ = notify.Close()
			notify = nil
			// The gate is terminated after the signal is recorded, so the
			// write resumes only once the signal is visible to the tracker.
			<-gate.terminated
		}
	case testChildDelayedForward:
		release := os.NewFile(3, "release-forward")
		forwardDeliveryTestHook = func() {
			if release == nil {
				return
			}
			_, _ = io.Copy(io.Discard, release)
			_ = release.Close()
			release = nil
		}
	case testChildSecondSignalAfterStop:
		forwardSignalsTestHook = func(chan<- os.Signal) {
			if err := os.WriteFile(os.Getenv(testChildMarkerEnv), nil, 0o600); err != nil {
				panic(err)
			}
			if err := signalCurrentThread(syscall.SIGTERM); err != nil {
				panic(err)
			}
		}
	default:
		os.Exit(m.Run())
	}
	SubscribeSIGPIPE()
	Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}
