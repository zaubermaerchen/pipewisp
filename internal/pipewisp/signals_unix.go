//go:build !windows

package pipewisp

// This file configures Unix signal handling and pipe-error classification.

import (
	"errors"
	"os"
	"os/signal"
	"syscall"
)

// Shells conventionally report signal termination as 128 plus the signal number.
const signalExitCodeBase = 128

func subscribePassthroughSignals() (*signalTracker, func()) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	return &signalTracker{signals: signals}, func() {
		signal.Stop(signals)
	}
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
