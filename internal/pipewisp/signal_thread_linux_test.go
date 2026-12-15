package pipewisp

// This file delivers a signal to the calling thread, so a test can place a
// signal at an exact point of the program.

import (
	"runtime"
	"syscall"
)

// signalCurrentThread returns after the signal has been delivered: a signal
// sent to the calling thread that does not block it is handled before the
// system call returns, so a default action has already ended the process.
func signalCurrentThread(sig syscall.Signal) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	return syscall.Tgkill(syscall.Getpid(), syscall.Gettid(), sig)
}
