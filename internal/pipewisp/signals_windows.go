//go:build windows

package pipewisp

// This file configures Windows interrupt handling and broken-pipe classification.

import (
	"errors"
	"os"
	"syscall"
)

const windowsErrorNoData = syscall.Errno(0xe8) // ERROR_NO_DATA (232): The pipe is being closed.

// pipewisp uses POSIX-compatible signal statuses for its cross-platform CLI contract.
const signalExitCodeBase = 128

func subscribePassthroughSignals(gate *diagnosticGate) (*signalTracker, func()) {
	return forwardSignals(gate, os.Interrupt)
}

// reraise does nothing: Windows has no equivalent, so Ctrl-C ends with exit
// status 130 (SPEC §8.5, Q-3).
func reraise(os.Signal) {}

// SubscribeSIGPIPE is a no-op: Windows has no SIGPIPE.
func SubscribeSIGPIPE() {}

func isBrokenPipe(err error) bool {
	return errors.Is(err, syscall.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windowsErrorNoData) ||
		errors.Is(err, syscall.EPIPE)
}

func signalExitCode(sig os.Signal) int {
	if sig == os.Interrupt {
		return signalExitCodeBase + int(syscall.SIGINT)
	}
	return 1
}
