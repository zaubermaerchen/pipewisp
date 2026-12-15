//go:build aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris

package pipewisp

// This file tests Unix event descriptor ownership, inheritance, and writes.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestEventEmitterMarksBothDescriptorsCloseOnExec(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	defer readEvents.Close()
	defer writeEvents.Close()

	// Make the effect observable: os.Pipe descriptors are close-on-exec, so
	// clear the flag on the caller's number first.
	originalFD := int(testEventFD(t, writeEvents))
	if _, err := unix.FcntlInt(uintptr(originalFD), unix.F_SETFD, 0); err != nil {
		t.Fatal(err)
	}

	var diagnostics bytes.Buffer
	emitter := newEventEmitter(originalFD, &diagnostics)
	if emitter == nil {
		t.Fatal("newEventEmitter() returned nil")
	}
	ownedFD := rawEventFD(t, emitter.file)
	if ownedFD == uintptr(originalFD) {
		t.Fatalf("event descriptor = %d, want a duplicate of %d", ownedFD, originalFD)
	}
	defer emitter.file.Close()

	for name, fd := range map[string]uintptr{"owned": ownedFD, "caller": uintptr(originalFD)} {
		flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
		if err != nil {
			t.Fatal(err)
		}
		if flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("%s event descriptor flags = %#x, want FD_CLOEXEC", name, flags)
		}
	}
}

func TestRunLeavesRejectedEventDescriptorInheritable(t *testing.T) {
	// A blocking pipe fails validation (O_NONBLOCK is required), so the
	// caller's descriptor flags must stay as they were (SPEC §7.3).
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	fd := int(write.Fd())
	if err := unix.SetNonblock(fd, false); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
		t.Fatal(err)
	}
	var output, diagnostics bytes.Buffer
	if got := Run([]string{"--events-fd", strconv.Itoa(fd)}, strings.NewReader("input"), &output, &diagnostics); got != 2 {
		t.Fatalf("Run() = %d, want 2; diagnostics = %q", got, diagnostics.String())
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC != 0 {
		t.Fatalf("rejected descriptor flags = %#x, want FD_CLOEXEC left clear", flags)
	}
}

const eventWriteMarker = "HOOK-WROTE-EVENT"

// eventWriteChild runs as the hook process. It tries to write the marker to the
// caller's original descriptor number and records the outcome, so the parent
// can tell whether the number was inherited. The number and the marker arrive
// through the environment, so the hook command text names only this binary.
func eventWriteChild() {
	fd, err := strconv.Atoi(os.Getenv(eventWriteFDEnv))
	if err != nil {
		panic(err)
	}
	result := "written"
	if _, err := unix.Write(fd, []byte(os.Getenv(eventWriteMarkerEnv)+"\n")); err != nil {
		result = "failed: " + err.Error()
	}
	if err := os.WriteFile(os.Getenv(eventWriteResultEnv), []byte(result), 0o600); err != nil {
		panic(err)
	}
	os.Exit(0)
}

const (
	eventWriteFDEnv     = "PIPEWISP_TEST_EVENT_FD"
	eventWriteMarkerEnv = "PIPEWISP_TEST_EVENT_MARKER"
	eventWriteResultEnv = "PIPEWISP_TEST_EVENT_RESULT"
)

// TestHookCannotWriteToEventDestination covers SPEC §7.3 (Q-4). Checking flags
// alone would not catch a reused descriptor number, so the hook itself (this
// test binary in child mode) tries to write to the caller's original number,
// and the reader must see nothing from it.
func TestHookCannotWriteToEventDestination(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	defer readEvents.Close()
	defer writeEvents.Close()
	originalFD := int(testEventFD(t, writeEvents))
	if _, err := unix.FcntlInt(uintptr(originalFD), unix.F_SETFD, 0); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(t.TempDir(), "write-result")
	t.Setenv(eventWriteFDEnv, strconv.Itoa(originalFD))
	t.Setenv(eventWriteMarkerEnv, eventWriteMarker)
	t.Setenv(eventWriteResultEnv, result)
	// Side-effect records echo the command text, so the marker stays in the
	// environment and out of the command.
	hook := testChildModeEnv + "=" + testChildEventWrite + " " + unixQuote(os.Args[0])

	var output, diagnostics bytes.Buffer
	args := []string{"--events-fd", strconv.Itoa(originalFD), "--on-ready", hook}
	if got := Run(args, strings.NewReader(""), &output, &diagnostics); got != 0 {
		t.Fatalf("Run() = %d, want 0; diagnostics = %q", got, diagnostics.String())
	}
	contents, err := os.ReadFile(result)
	if err != nil {
		t.Fatalf("hook did not run: %v", err)
	}
	// The write result is only logged: the hook may reuse the same number for
	// another destination, so success there does not mean the event
	// destination was inherited (SPEC §7.3, Q-4). The reader decides.
	t.Logf("hook write to descriptor %d: %s", originalFD, strings.TrimSpace(string(contents)))
	// Closing the caller's end leaves no writer, so the reader sees EOF; a
	// hook that kept the descriptor open would already have exited by now.
	if err := writeEvents.Close(); err != nil {
		t.Fatal(err)
	}
	received, err := io.ReadAll(readEvents)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(received, []byte(eventWriteMarker)) {
		t.Fatalf("event destination received hook output: %q", received)
	}
	if !bytes.Contains(received, []byte(`"event":"ready"`)) {
		t.Fatalf("event destination = %q, want pipewisp's own ready record", received)
	}
}

func TestEventEmitterClosesOnlyOwnedDescriptor(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	defer readEvents.Close()
	defer writeEvents.Close()

	originalFD := int(testEventFD(t, writeEvents))
	emitter := newEventEmitter(originalFD, io.Discard)
	if emitter == nil {
		t.Fatal("newEventEmitter() returned nil")
	}
	ownedFD := rawEventFD(t, emitter.file)
	emitter.close()

	if _, err := unix.FcntlInt(ownedFD, unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		t.Fatalf("owned descriptor error = %v, want EBADF", err)
	}
	if _, err := writeEvents.Stat(); err != nil {
		t.Fatalf("closing emitter closed caller descriptor: %v", err)
	}
}

func TestEventEmitterWriteDoesNotWaitForFullConsumer(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	defer readEvents.Close()
	defer writeEvents.Close()
	writeFD := int(testEventFD(t, writeEvents))
	originalFlags, err := unix.FcntlInt(uintptr(writeFD), unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Fill the pipe through a temporary nonblocking duplicate while keeping the
	// caller's descriptor blocking. A direct write through the borrowed
	// descriptor would otherwise wait forever for a consumer.
	filler, err := unix.Dup(writeFD)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(filler)
	if err := unix.SetNonblock(filler, true); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	for {
		if _, err := unix.Write(filler, buffer); err != nil {
			if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
				break
			}
			t.Fatal(err)
		}
	}
	if _, err := unix.FcntlInt(uintptr(writeFD), unix.F_SETFL, originalFlags); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	diagnostics := newNotifyingDiagnosticWriter()
	status := make(chan int, 1)
	go func() {
		status <- Run([]string{"--events-fd", strconv.Itoa(writeFD)}, strings.NewReader("input"), &output, diagnostics)
	}()

	select {
	case got := <-status:
		if got != 0 {
			t.Fatalf("Run() status = %d, want 0; diagnostics = %q", got, diagnostics.String())
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Run() waited for an event consumer that could not accept a write")
	}
	if got, want := output.String(), "input"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	diagnostics.waitWarning(t)
	if got := strings.Count(diagnostics.String(), "events disabled:"); got != 1 {
		t.Fatalf("diagnostics = %q, want one event warning", diagnostics.String())
	}
	if got, err := unix.FcntlInt(uintptr(writeFD), unix.F_GETFL, 0); err != nil {
		t.Fatal(err)
	} else if got&unix.O_NONBLOCK != originalFlags&unix.O_NONBLOCK {
		t.Fatalf("caller descriptor blocking mode = %#x, want %#x", got&unix.O_NONBLOCK, originalFlags&unix.O_NONBLOCK)
	}
}

func TestRunDoesNotWaitForBlockedStderrWarning(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	_ = readEvents.Close()
	defer writeEvents.Close()
	readDiagnostics, writeDiagnostics, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer readDiagnostics.Close()
	defer writeDiagnostics.Close()
	fd := int(writeDiagnostics.Fd())
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags|unix.O_NONBLOCK); err != nil {
		t.Fatal(err)
	}
	for {
		_, err := unix.Write(fd, make([]byte, 4096))
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	status := make(chan int, 1)
	go func() {
		status <- Run([]string{"--events-fd", strconv.FormatUint(uint64(testEventFD(t, writeEvents)), 10)}, strings.NewReader("input"), &output, writeDiagnostics)
	}()
	select {
	case got := <-status:
		if got != 0 {
			t.Fatalf("Run() status = %d, want 0", got)
		}
	case <-time.After(time.Second):
		t.Fatal("Run() waited for blocked stderr warning")
	}
	if got := output.String(); got != "input" {
		t.Fatalf("stdout = %q, want input", got)
	}
}

func TestUnixEventDescriptorRejectsBlockingAndRegularFilesBeforeInput(t *testing.T) {
	regular, err := os.CreateTemp(t.TempDir(), "events-")
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()
	read, write := newObservationPipe(t)
	defer read.Close()
	defer write.Close()
	if err := unix.SetNonblock(int(write.Fd()), false); err != nil {
		t.Fatal(err)
	}
	for _, file := range []*os.File{regular, write} {
		input := &writerToReader{data: []byte("payload")}
		var output, diagnostics bytes.Buffer
		if got := Run([]string{"--events-fd", strconv.Itoa(int(file.Fd()))}, input, &output, &diagnostics); got != 2 {
			t.Fatalf("Run(%v) = %d, want 2; diagnostics = %q", file.Name(), got, diagnostics.String())
		}
		if input.writeToCalled || output.Len() != 0 {
			t.Fatal("invalid event descriptor processed stdin")
		}
	}
}

func TestUnixEventEmitterDisablesAfterModeChangeWithoutChangingBorrowedFlags(t *testing.T) {
	read, write := newObservationPipe(t)
	defer read.Close()
	defer write.Close()
	borrowed := int(testEventFD(t, write))
	diagnostics := newNotifyingDiagnosticWriter()
	emitter := newEventEmitter(borrowed, diagnostics)
	if emitter == nil {
		t.Fatal("newEventEmitter() returned nil")
	}
	defer emitter.close()
	if err := unix.SetNonblock(borrowed, false); err != nil {
		t.Fatal(err)
	}
	emitter.emit("ready")
	emitter.emit("shutdown")
	diagnostics.waitWarning(t)
	if got := strings.Count(diagnostics.String(), "events disabled:"); got != 1 {
		t.Fatalf("warnings = %d: %q", got, diagnostics.String())
	}
	flags, err := unix.FcntlInt(uintptr(borrowed), unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.O_NONBLOCK != 0 {
		t.Fatal("borrowed mode changed")
	}
}

func TestUnixEventDescriptorAcceptsNonblockingSocket(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[0])
	defer unix.Close(pair[1])
	if err := unix.SetNonblock(pair[0], true); err != nil {
		t.Fatal(err)
	}
	if err := validateEventDescriptor(pair[0]); err != nil {
		t.Fatalf("socket rejected: %v", err)
	}
}
