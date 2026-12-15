//go:build !windows && !aix && !android && !darwin && !dragonfly && !freebsd && !illumos && !ios && !linux && !netbsd && !openbsd && !solaris

package pipewisp

// This file disables event streams on platforms without a safe descriptor
// duplication and no-wait write primitive.

import (
	"errors"
	"os"
)

// eventsFDSupported feeds the --describe capabilities (SPEC §9, Q-7).
const eventsFDSupported = false

var errEventFDUnsupported = errors.New("event file descriptors are unsupported on this platform")

func validateEventDescriptor(int) error {
	return errEventFDUnsupported
}

func duplicateEventFile(int) (*os.File, error) {
	return nil, errEventFDUnsupported
}

func writeEvent(file *os.File, data []byte) (int, error) {
	return file.Write(data)
}
