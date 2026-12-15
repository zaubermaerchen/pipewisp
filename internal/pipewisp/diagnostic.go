package pipewisp

// This file writes pre-start diagnostics, and the diagnostic of a failed
// meta-option output, so that a closed or stalled stderr cannot keep the
// process from exiting with status 2 (SPEC §3.6; shared spec C3, G3) or 1. Runtime diagnostics do not use it: they stay synchronous behind
// diagnosticGate (SPEC §8.4, §11.1).

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"
)

// diagnosticWaitLimit bounds how long a pre-start diagnostic may delay the exit.
const diagnosticWaitLimit = 200 * time.Millisecond

// reportPreStartDiagnostic writes err as a pre-start diagnostic. The prefix is
// always the plain "pipewisp: ", even when a valid --name was given, because
// the instance name applies to runtime diagnostics only (SPEC §3.4, §11.1).
func reportPreStartDiagnostic(stderr io.Writer, err error) {
	writeDiagnostic(stderr, verbosePrefix+"%v\n", err)
}

// writeDiagnostic formats one message, writes it with a single write, and
// waits for that write for at most diagnosticWaitLimit. pipewisp exits right
// after a pre-start error, so a write still blocked at the bound (a full
// stderr pipe) is abandoned instead of holding the process, and the diagnostic
// may be lost. A closed reader surfaces as an ignored EPIPE error; SIGPIPE is
// already subscribed by the entry point (SPEC §8.1).
//
// Only writers known never to block are written synchronously. Any other
// writer, including ones that merely wrap a pipe, can block, so it gets the
// bounded path.
func writeDiagnostic(w io.Writer, format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	if neverBlocks(w) {
		_, _ = io.WriteString(w, message)
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.WriteString(w, message)
	}()
	timer := time.NewTimer(diagnosticWaitLimit)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// neverBlocks reports whether a write to w is known to return without waiting
// for another party. It is an allowlist: an unknown writer is assumed to block.
func neverBlocks(w io.Writer) bool {
	switch w.(type) {
	case *bytes.Buffer, *strings.Builder:
		return true
	}
	return w == io.Discard
}
