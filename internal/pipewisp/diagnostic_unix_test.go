//go:build !windows

package pipewisp

// This file exercises the real binary with a stalled stderr on pre-start
// error paths, so that the exit-2 contract holds even when the stderr reader
// never reads (SPEC §3.6; shared spec C3, G3). Closed stderr is covered in
// exit_status_unix_test.go.

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

// fullBlockingPipe returns a pipe write end whose buffer is full and which is
// back in blocking mode, so the next write blocks until a reader drains it.
// The read end stays open and unread.
func fullBlockingPipe(t *testing.T) *os.File {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	fd := int(writer.Fd()) // Fd switches the descriptor to blocking mode.
	if err := syscall.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 4096)
	for {
		if _, err := syscall.Write(fd, chunk); err != nil {
			if err == syscall.EAGAIN {
				break
			}
			t.Fatal(err)
		}
	}
	if err := syscall.SetNonblock(fd, false); err != nil {
		t.Fatal(err)
	}
	return writer
}

func TestSubprocessPreStartErrorWithStalledStderrExitsTwo(t *testing.T) {
	binary := buildPipewispBinary(t)
	const payload = "must stay unread\n"
	for _, args := range [][]string{
		{"--bogus"},
		{"--idle=0"},
		{"--events-fd=2"},
		{"--events-fd=999"},
		{"--name=relay", "--events-fd=999"},
		{"--version", "--idle=1s"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			stdin, stdout := unreadStdin(t, payload), captureFile(t, "stdout")
			status := runBinaryStatus(t, binary, args, stdin, stdout, fullBlockingPipe(t))
			assertExitStatus(t, status, 2)
			if got := fileContents(t, stdout); got != "" {
				t.Fatalf("stdout = %q, want empty", got)
			}
			assertStdinUnread(t, stdin, payload)
		})
	}
}

// A full stdout (ENOSPC, not a disconnect) with a stalled stderr must still
// end with exit 1: the diagnostic is bounded like a pre-start one (SPEC §10).
func TestSubprocessMetaOutputFailureWithStalledStderrExitsOne(t *testing.T) {
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("/dev/full is unavailable: %v", err)
	}
	t.Cleanup(func() { _ = full.Close() })
	binary := buildPipewispBinary(t)
	for _, args := range [][]string{{"--version"}, {"--describe"}, {"--help"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			status := runBinaryStatus(t, binary, args, unreadStdin(t, "x"), full, fullBlockingPipe(t))
			assertExitStatus(t, status, 1)
		})
	}
}
