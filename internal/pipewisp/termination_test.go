package pipewisp

// This file verifies that the stderr gate keeps writes synchronous until a
// termination signal and then stops waiting for a stalled writer (SPEC §8.4).

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

// failWithin bounds waits in these tests; it only decides failure.
const failWithin = 15 * time.Second

// stallWriter blocks every Write until release is closed and reports each
// entry on entered.
type stallWriter struct {
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	got     []string
}

func newStallWriter() *stallWriter {
	return &stallWriter{entered: make(chan struct{}, 16), release: make(chan struct{})}
}

func (w *stallWriter) Write(p []byte) (int, error) {
	w.entered <- struct{}{}
	<-w.release
	w.mu.Lock()
	defer w.mu.Unlock()
	w.got = append(w.got, string(p))
	return len(p), nil
}

func (w *stallWriter) written() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.got...)
}

func waitEntered(t *testing.T, w *stallWriter) {
	t.Helper()
	select {
	case <-w.entered:
	case <-time.After(failWithin):
		t.Fatal("underlying writer was not entered")
	}
}

func writeAsync(gate *diagnosticGate, data string) <-chan error {
	done := make(chan error, 1)
	go func() {
		n, err := gate.Write([]byte(data))
		if err == nil && n != len(data) {
			err = errShortGateWrite
		}
		done <- err
	}()
	return done
}

var errShortGateWrite = &shortWriteError{}

type shortWriteError struct{}

func (*shortWriteError) Error() string { return "short write" }

func TestDiagnosticGatePassesWritesThroughBeforeTermination(t *testing.T) {
	var out bytes.Buffer
	gate := newDiagnosticGate(&out)
	for _, line := range []string{"one\n", "two\n", "three\n"} {
		if n, err := gate.Write([]byte(line)); n != len(line) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", line, n, err)
		}
	}
	if got, want := out.String(), "one\ntwo\nthree\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestDiagnosticGateWriteBlocksUntilTerminated(t *testing.T) {
	stall := newStallWriter()
	gate := newDiagnosticGate(stall)
	done := writeAsync(gate, "blocked\n")
	waitEntered(t, stall)
	select {
	case err := <-done:
		t.Fatalf("Write returned before termination or completion: %v", err)
	default:
	}

	gate.terminate()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("abandoned Write error = %v, want nil", err)
		}
	case <-time.After(failWithin):
		t.Fatal("Write was not released by termination")
	}
	close(stall.release)
}

func TestDiagnosticGateDropsWritesWhileAbandonedWriteIsStuck(t *testing.T) {
	stall := newStallWriter()
	gate := newDiagnosticGate(stall)
	first := writeAsync(gate, "first\n")
	waitEntered(t, stall)
	gate.terminate()
	<-first

	if n, err := gate.Write([]byte("later\n")); n != len("later\n") || err != nil {
		t.Fatalf("dropped Write = %d, %v, want success", n, err)
	}
	select {
	case <-stall.entered:
		t.Fatal("a write reached the stuck writer after termination")
	default:
	}

	// The abandoned write copied its data, so the caller's buffer may change.
	close(stall.release)
	deadline := time.After(failWithin)
	for len(stall.written()) == 0 {
		select {
		case <-deadline:
			t.Fatal("abandoned write never completed")
		case <-time.After(time.Millisecond):
		}
	}
	if got := stall.written(); len(got) != 1 || got[0] != "first\n" {
		t.Fatalf("written = %q, want only the first write", got)
	}
}

func TestDiagnosticGateCopiesBufferOfAbandonedWrite(t *testing.T) {
	stall := newStallWriter()
	gate := newDiagnosticGate(stall)
	buf := []byte("original")
	done := make(chan struct{})
	go func() {
		_, _ = gate.Write(buf)
		close(done)
	}()
	waitEntered(t, stall)
	gate.terminate()
	<-done
	copy(buf, "REUSED!!")
	close(stall.release)
	deadline := time.After(failWithin)
	for len(stall.written()) == 0 {
		select {
		case <-deadline:
			t.Fatal("abandoned write never completed")
		case <-time.After(time.Millisecond):
		}
	}
	if got := stall.written()[0]; got != "original" {
		t.Fatalf("written = %q, want the data as of the call", got)
	}
}

func TestDiagnosticGateStillWritesAfterTerminationWhenWriterIsHealthy(t *testing.T) {
	var out bytes.Buffer
	gate := newDiagnosticGate(&out)
	gate.terminate()
	if n, err := gate.Write([]byte("after\n")); n != len("after\n") || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if got := out.String(); got != "after\n" {
		t.Fatalf("output = %q, want the write after termination to arrive", got)
	}
}

func TestDiagnosticGateBoundsWriteStartedAfterTermination(t *testing.T) {
	stall := newStallWriter()
	gate := newDiagnosticGate(stall)
	gate.terminate()
	done := writeAsync(gate, "late\n")
	waitEntered(t, stall)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Write error = %v, want nil", err)
		}
	case <-time.After(failWithin):
		t.Fatal("a write after termination was not abandoned")
	}
	close(stall.release)
}

func TestDiagnosticGateReturnsWriterErrors(t *testing.T) {
	gate := newDiagnosticGate(failingWriter{})
	if _, err := gate.Write([]byte("x")); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Write error = %v, want the writer's error", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, &boomError{} }

type boomError struct{}

func (*boomError) Error() string { return "boom" }
