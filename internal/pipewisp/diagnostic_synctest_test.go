//go:build go1.25

//go:debug asynctimerchan=0

// synctest requires synchronous timer channels; keep the Go 1.22 module
// minimum while selecting that behavior only for this test binary.

package pipewisp

// This file pins the pre-start diagnostic wait bound with virtual time, so the
// exact bound is checked without a real-time sleep (SPEC §3.6).

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestWriteDiagnosticSynctestWaitsExactlyTwoHundredMilliseconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		// synctest.Test waits for every goroutine in the bubble, so release
		// the abandoned write on every return, including a failed check.
		defer close(release)
		entered := make(chan struct{}, 1)
		w := writerFunc(func(p []byte) (int, error) {
			entered <- struct{}{}
			<-release
			return len(p), nil
		})

		start := time.Now()
		writeDiagnostic(w, "pipewisp: x\n")
		elapsed := time.Since(start)

		// The literal is the SPEC §3.6 value, independent of diagnosticWaitLimit.
		if want := 200 * time.Millisecond; elapsed != want {
			t.Fatalf("writeDiagnostic waited %v, want exactly %v", elapsed, want)
		}
		select {
		case <-entered:
		default:
			t.Fatal("writer was not entered")
		}
	})
}
