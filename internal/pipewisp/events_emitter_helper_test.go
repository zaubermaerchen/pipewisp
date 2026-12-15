package pipewisp

// This file supplies the event emitter shorthand to tests on every platform,
// because untagged tests use it.

import "io"

// newEventEmitter opens the emitter and reports a setup failure to
// diagnostics. Production reports it as a pre-start error instead (SPEC §3.6),
// so the tests that only need an emitter use this shorthand.
func newEventEmitter(fd int, diagnostics io.Writer) *eventEmitter {
	emitter, err := openEventEmitter(fd, diagnostics)
	if err != nil {
		reportDiagnostic(diagnostics, err)
		return nil
	}
	return emitter
}
