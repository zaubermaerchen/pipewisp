//go:build !windows && !linux

package pipewisp

// This file is the fallback for systems without a thread-directed kill. The
// signal is process-directed, so delivery is not synchronous there.

import "syscall"

func signalCurrentThread(sig syscall.Signal) error {
	return syscall.Kill(syscall.Getpid(), sig)
}
