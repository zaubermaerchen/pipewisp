package pipewisp

// This file verifies that pre-start diagnostics are written once, and that a
// writer that can block cannot keep the exit from happening (SPEC §3.6, §10;
// shared spec C3, G3).

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// failureDeadline only decides failure. A blocked diagnostic is abandoned
// after diagnosticWaitLimit (200 ms), so a few times that catches a regression
// to an unbounded wait while leaving room for CI scheduling.
const failureDeadline = 3 * time.Second

// blockedWriter returns a writer that is not an *os.File and whose writes
// block until the test ends, like a full stderr pipe wrapped by another writer.
func blockedWriter(t *testing.T) io.Writer {
	t.Helper()
	reader, writer := io.Pipe()
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	return writer
}

// runWithin runs fn and fails the test if it does not return in time.
func runWithin(t *testing.T, fn func() int) int {
	t.Helper()
	result := make(chan int, 1)
	go func() { result <- fn() }()
	select {
	case code := <-result:
		return code
	case <-time.After(failureDeadline):
		t.Fatal("run did not return: the diagnostic write blocked the exit")
		return -1
	}
}

type recordingWriter struct {
	mu     sync.Mutex
	writes [][]byte
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes = append(w.writes, append([]byte(nil), p...))
	return len(p), nil
}

func (w *recordingWriter) snapshot() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]byte(nil), w.writes...)
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The writer reports each write on a channel, so the test waits for the write
// itself and not for the 200 ms bound; the deadline only decides failure.
func TestWriteDiagnosticWritesOneFormattedMessage(t *testing.T) {
	writes := make(chan []byte, 4)
	w := writerFunc(func(p []byte) (int, error) {
		writes <- append([]byte(nil), p...)
		return len(p), nil
	})
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		writeDiagnostic(w, "pipewisp: %v\n", errors.New("boom"))
	}()
	select {
	case got := <-writes:
		if string(got) != "pipewisp: boom\n" {
			t.Fatalf("write = %q, want the whole message", got)
		}
	case <-time.After(failureDeadline):
		t.Fatal("the message was not written")
	}
	select {
	case <-returned:
	case <-time.After(failureDeadline):
		t.Fatal("writeDiagnostic did not return")
	}
	if extra := len(writes); extra != 0 {
		t.Fatalf("%d more writes, want exactly one", extra)
	}
}

func TestWriteDiagnosticIsSynchronousForNonBlockingWriters(t *testing.T) {
	var buffer bytes.Buffer
	var builder strings.Builder
	writeDiagnostic(&buffer, "a%d", 1)
	writeDiagnostic(&builder, "b%d", 2)
	writeDiagnostic(io.Discard, "c%d", 3)
	if buffer.String() != "a1" || builder.String() != "b2" {
		t.Fatalf("buffer=%q builder=%q", buffer.String(), builder.String())
	}
	for _, w := range []io.Writer{&buffer, &builder, io.Discard} {
		if !neverBlocks(w) {
			t.Fatalf("neverBlocks(%T) = false", w)
		}
	}
	for _, w := range []io.Writer{&recordingWriter{}, io.MultiWriter(&buffer), blockedWriter(t), nil} {
		if neverBlocks(w) {
			t.Fatalf("neverBlocks(%T) = true; only the allowlist is synchronous", w)
		}
	}
}

// gatedWriter reports entry on entered and holds each write until release is
// closed, so the test decides when the slow write finishes.
type gatedWriter struct {
	recordingWriter
	entered chan struct{}
	release chan struct{}
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	w.entered <- struct{}{}
	<-w.release
	return w.recordingWriter.Write(p)
}

// The writer is released only after it has been entered, so the write is
// observed in progress. A release that comes after diagnosticWaitLimit may
// find the diagnostic already abandoned, so the test asserts only that the call
// returns before failureDeadline and that any delivered write is the whole
// message, not that the message is delivered.
func TestWriteDiagnosticReturnsWhenGatedWriterIsReleased(t *testing.T) {
	w := &gatedWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		writeDiagnostic(w, "msg\n")
	}()
	select {
	case <-w.entered:
	case <-time.After(failureDeadline):
		t.Fatal("writer was not entered")
	}
	close(w.release)
	select {
	case <-done:
	case <-time.After(failureDeadline):
		t.Fatal("writeDiagnostic did not return after the writer was released")
	}
	for _, p := range w.snapshot() {
		if string(p) != "msg\n" {
			t.Fatalf("write = %q, want the whole message", p)
		}
	}
}

func TestWriteDiagnosticIsBoundedForBlockingWriter(t *testing.T) {
	w := blockedWriter(t)
	start := time.Now()
	runWithin(t, func() int { writeDiagnostic(w, "pipewisp: x\n"); return 0 })
	if elapsed := time.Since(start); elapsed < diagnosticWaitLimit/2 {
		t.Fatalf("returned after %v, before the bound was reached", elapsed)
	}
}

func TestWriteDiagnosticIgnoresWriteError(t *testing.T) {
	writer := writerFunc(func([]byte) (int, error) { return 0, errors.New("closed") })
	runWithin(t, func() int { writeDiagnostic(writer, "x"); return 0 })
}

// failEventDescriptorDuplication returns an --events-fd value that passes
// validation but whose duplication fails through the test hook, so the
// setup-failure path is reached without depending on the host descriptors. It
// replaces a package variable, so callers must not run in parallel.
func failEventDescriptorDuplication(t *testing.T) string {
	t.Helper()
	// Keep both ends referenced until the test ends: newObservationPipe does not
	// register cleanup, and an unreferenced writer could be finalized (closed)
	// before Run validates its descriptor number.
	read, write := newObservationPipe(t)
	t.Cleanup(func() {
		_ = read.Close()
		_ = write.Close()
	})
	fd := int(testEventFD(t, write))
	original := duplicateEventFileHook
	duplicateEventFileHook = func(int) (*os.File, error) { return nil, errors.New("duplicate failed") }
	t.Cleanup(func() { duplicateEventFileHook = original })
	return "--events-fd=" + strconv.Itoa(fd)
}

// preStartCase is one pre-start error. A non-nil prepare builds the arguments
// after arranging a failure that the arguments alone cannot cause.
type preStartCase struct {
	name    string
	args    []string
	prepare func(t *testing.T) []string
}

func (c preStartCase) resolve(t *testing.T) []string {
	if c.prepare != nil {
		return c.prepare(t)
	}
	return c.args
}

func eventsFDSetupFailure(prefix ...string) preStartCase {
	return preStartCase{
		name: strings.Join(append(prefix, "events-fd-setup-failure"), "_"),
		prepare: func(t *testing.T) []string {
			return append(append([]string(nil), prefix...), failEventDescriptorDuplication(t))
		},
	}
}

func TestPreStartErrorsExitTwoWithBlockedDiagnosticWriter(t *testing.T) {
	for _, c := range []preStartCase{
		{name: "--bogus", args: []string{"--bogus"}},
		{name: "positional", args: []string{"positional"}},
		{name: "--idle=0", args: []string{"--idle=0"}},
		{name: "--events-fd=2", args: []string{"--events-fd=2"}},
		{name: "--events-fd=2147483647", args: []string{"--events-fd=2147483647"}},
		{name: "--name=x_--events-fd=2147483647", args: []string{"--name=x", "--events-fd=2147483647"}},
		{name: "--version_--idle=1s", args: []string{"--version", "--idle=1s"}},
		eventsFDSetupFailure(),
		eventsFDSetupFailure("--name=x"),
	} {
		t.Run(c.name, func(t *testing.T) {
			args := c.resolve(t)
			input := &panicReader{}
			var output bytes.Buffer
			got := runWithin(t, func() int { return Run(args, input, &output, blockedWriter(t)) })
			if got != 2 {
				t.Fatalf("status = %d, want 2", got)
			}
			if output.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", output.Bytes())
			}
		})
	}
}

func TestPreStartDiagnosticIsOneWrite(t *testing.T) {
	writes := make(chan []byte, 4)
	w := writerFunc(func(p []byte) (int, error) {
		writes <- append([]byte(nil), p...)
		return len(p), nil
	})
	if got := runWithin(t, func() int { return Run([]string{"--bogus"}, strings.NewReader(""), io.Discard, w) }); got != 2 {
		t.Fatalf("status = %d", got)
	}
	// Wait for the write itself; the 200 ms bound may expire first on a slow
	// scheduler, which is not a failure of the one-write contract.
	var first []byte
	select {
	case first = <-writes:
	case <-time.After(failureDeadline):
		t.Fatal("the diagnostic was not written")
	}
	if !strings.HasPrefix(string(first), "pipewisp: ") || !strings.HasSuffix(string(first), "\n") {
		t.Fatalf("write = %q", first)
	}
	if extra := len(writes); extra != 0 {
		t.Fatalf("%d more writes, want exactly one", extra)
	}
}

// SPEC §3.4 and §11.1: pre-start diagnostics keep the plain prefix even when a
// valid --name is present; only runtime diagnostics carry pipewisp[NAME].
func TestPreStartDiagnosticsIgnoreInstanceName(t *testing.T) {
	for _, c := range []preStartCase{
		{name: "--name=relay_--bogus", args: []string{"--name=relay", "--bogus"}},
		{name: "--name=relay_--events-fd=2147483647", args: []string{"--name=relay", "--events-fd=2147483647"}},
		eventsFDSetupFailure("--name=relay"),
	} {
		t.Run(c.name, func(t *testing.T) {
			args := c.resolve(t)
			var diagnostics bytes.Buffer
			if got := Run(args, strings.NewReader(""), io.Discard, &diagnostics); got != 2 {
				t.Fatalf("status = %d, want 2; diagnostics = %q", got, diagnostics.String())
			}
			if got := diagnostics.String(); !strings.HasPrefix(got, "pipewisp: ") {
				t.Fatalf("diagnostics = %q, want the plain pipewisp: prefix", got)
			}
			if c.prepare != nil {
				if got := diagnostics.String(); !strings.Contains(got, "set up --events-fd "+strings.TrimPrefix(args[len(args)-1], "--events-fd=")+": duplicate failed") {
					t.Fatalf("diagnostics = %q, want the --events-fd setup failure named", got)
				}
			}
		})
	}
}
