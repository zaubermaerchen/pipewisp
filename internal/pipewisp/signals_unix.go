//go:build !windows

package pipewisp

// This file configures Unix signal handling and pipe-error classification.

import (
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Shells conventionally report signal termination as 128 plus the signal number.
const signalExitCodeBase = 128

// reraiseGrace is how long to wait for the re-raised signal to end the process
// before the caller falls back to exit(128+n) (SPEC §8.2, Q-18).
const reraiseGrace = 100 * time.Millisecond

// Test-only injection points; they are set from _test.go files only.
var (
	// signalIgnored reports whether a signal was ignored at startup.
	signalIgnored = signal.Ignored
	// killSelf delivers a signal to this process.
	killSelf = func(sig syscall.Signal) error { return syscall.Kill(os.Getpid(), sig) }
)

// terminationSignals returns the signals to subscribe. SIGINT and SIGHUP that
// were ignored at startup stay ignored and are not subscribed (shared spec
// C4.1). SIGTERM is always included, so the list is never empty:
// signal.Notify with no signals subscribes to every signal.
func terminationSignals(ignored func(os.Signal) bool) []os.Signal {
	signals := []os.Signal{syscall.SIGTERM}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGHUP} {
		if !ignored(sig) {
			signals = append(signals, sig)
		}
	}
	return signals
}

func subscribePassthroughSignals(gate *diagnosticGate) (*signalTracker, func()) {
	return forwardSignals(gate, terminationSignals(signalIgnored)...)
}

// reraise ends the process by sig itself, so a parent that inspects the wait
// status sees a termination by that signal instead of exit(128+n) (SPEC §8.2,
// shared spec C4.1, G2). Only sig is reset: the SIGPIPE subscription stays.
// It returns if the signal did not end the process, and the caller then falls
// back to exit(128+n).
func reraise(sig os.Signal) {
	number, ok := sig.(syscall.Signal)
	if !ok {
		return
	}
	signal.Reset(number)
	if err := killSelf(number); err != nil {
		return
	}
	time.Sleep(reraiseGrace)
}

// SubscribeSIGPIPE must run first in main, before anything is written to
// stdout or stderr. Go raises SIGPIPE for an EPIPE on fd 1 and fd 2 unless it
// is subscribed, so a closed reader would otherwise kill the process before
// help, version, or a pre-start diagnostic could finish (SPEC §8.1, interface
// spec G3). Subscribing is what matters: Notify never blocks and drops signals
// when the channel is full, so nothing needs to read it. signal.Ignore is not
// used because SIG_IGN is inherited by exec'd hooks, while a Notify
// subscription reverts to the default disposition after exec.
func SubscribeSIGPIPE() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
}

func isBrokenPipe(err error) bool {
	return errors.Is(err, syscall.EPIPE)
}

func signalExitCode(sig os.Signal) int {
	switch sig {
	case os.Interrupt:
		return signalExitCodeBase + int(syscall.SIGINT)
	case syscall.SIGTERM:
		return signalExitCodeBase + int(syscall.SIGTERM)
	case syscall.SIGHUP:
		return signalExitCodeBase + int(syscall.SIGHUP)
	default:
		return 1
	}
}
