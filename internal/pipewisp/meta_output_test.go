package pipewisp

// This file verifies the exit status and output of --help, --version and
// --describe: --help precedence and handling of output write failures.

import (
	"bytes"
	"errors"
	"strings"
	"syscall"
	"testing"
)

// metaShortWriter accepts at most one byte per call and reports no error, so
// a caller that ignores the byte count loses output silently.
type metaShortWriter struct{}

func (metaShortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return 1, nil
}

func TestRunHelpTakesPrecedenceOverOtherArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--help", "--idle=1s"}, {"-h", "input"}, {"--idle=1s", "--help"}, {"--bogus", "-h"},
		{"--idle=0", "--help"}, {"--idle", "-h"}, {"--idle", "--help"}, {"--events-fd=1", "--help"},
		{"--events-fd", "--help"}, {"--name", "-h"}, {"--on-ready", "--help"}, {"--version", "--help"},
		{"--help", "--version"}, {"--describe", "-h"}, {"-h", "--describe"}, {"--help", "--help"},
		{"-h", "-h", "extra"}, {"--verbose=true", "--help"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var output, diagnostics bytes.Buffer
			if got := Run(args, panicReader{}, &output, &diagnostics); got != 0 {
				t.Fatalf("Run(%q) = %d, want 0; stderr=%q", args, got, diagnostics.String())
			}
			if !strings.HasPrefix(output.String(), "Usage:") || diagnostics.Len() != 0 {
				t.Fatalf("stdout=%q stderr=%q", output.String(), diagnostics.String())
			}
		})
	}
}

func TestRunHelpIgnoresNonExactMatches(t *testing.T) {
	// An equals form is not an exact match, so it stays an ordinary argument.
	for _, tc := range []struct {
		args []string
		want int
	}{
		{args: []string{"--help=x"}, want: 2},
		{args: []string{"--name=-h"}, want: 0},
		{args: []string{"--name=--help"}, want: 0},
	} {
		t.Run(strings.Join(tc.args, "_"), func(t *testing.T) {
			var output, diagnostics bytes.Buffer
			got := Run(tc.args, strings.NewReader(""), &output, &diagnostics)
			if strings.HasPrefix(output.String(), "Usage:") {
				t.Fatalf("Run(%q) printed usage", tc.args)
			}
			if got != tc.want {
				t.Fatalf("Run(%q) = %d, want %d (stderr %q)", tc.args, got, tc.want, diagnostics.String())
			}
		})
	}
}

func TestRunMetaOptionWriteFailures(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--version"}, {"--describe"}} {
		name := strings.Join(args, "_")
		t.Run(name+"/downstream disconnect", func(t *testing.T) {
			var diagnostics bytes.Buffer
			if got := Run(args, panicReader{}, errorWriter{err: syscall.EPIPE}, &diagnostics); got != 0 {
				t.Fatalf("Run(%q) = %d, want 0", args, got)
			}
			if diagnostics.Len() != 0 {
				t.Fatalf("stderr = %q, want no diagnostic", diagnostics.String())
			}
		})
		t.Run(name+"/wrapped downstream disconnect", func(t *testing.T) {
			var diagnostics bytes.Buffer
			wrapped := errors.Join(errors.New("write"), syscall.EPIPE)
			if got := Run(args, panicReader{}, errorWriter{err: wrapped}, &diagnostics); got != 0 {
				t.Fatalf("Run(%q) = %d, want 0", args, got)
			}
		})
		t.Run(name+"/other error", func(t *testing.T) {
			var diagnostics bytes.Buffer
			if got := Run(args, panicReader{}, errorWriter{err: errors.New("output unavailable")}, &diagnostics); got != 1 {
				t.Fatalf("Run(%q) = %d, want 1", args, got)
			}
			if !strings.HasPrefix(diagnostics.String(), "pipewisp: ") || !strings.Contains(diagnostics.String(), "output unavailable") {
				t.Fatalf("stderr = %q, want a diagnostic naming the write error", diagnostics.String())
			}
		})
		t.Run(name+"/short write", func(t *testing.T) {
			var diagnostics bytes.Buffer
			if got := Run(args, panicReader{}, metaShortWriter{}, &diagnostics); got != 1 {
				t.Fatalf("Run(%q) = %d, want 1", args, got)
			}
			if !strings.Contains(diagnostics.String(), "short write") {
				t.Fatalf("stderr = %q, want short write diagnostic", diagnostics.String())
			}
		})
	}
}

// A failed write of the meta output reports its diagnostic with the same bound
// as a pre-start diagnostic, so a stalled stderr cannot keep the exit at 1
// from happening (SPEC §3.6, §10). The failure deadline only decides failure.
func TestRunMetaOptionWriteFailureWithBlockedDiagnosticWriterExitsOne(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--version"}, {"--describe"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			got := runWithin(t, func() int {
				return Run(args, panicReader{}, errorWriter{err: errors.New("output unavailable")}, blockedWriter(t))
			})
			if got != 1 {
				t.Fatalf("Run(%q) = %d, want 1", args, got)
			}
		})
	}
}

func TestRunArgumentErrorsExitTwoWithoutTouchingStreams(t *testing.T) {
	for _, args := range [][]string{
		{"--unknown"}, {"positional"}, {"--idle=0"}, {"--idle"}, {"--idle=1s"}, {"--name="},
		{"--on-ready="}, {"--events-fd=abc"}, {"--events-fd=2"}, {"--events-fd"}, {"--verbose", "--verbose"},
		{"--version", "--verbose"}, {"--describe", "--verbose"}, {"--on-idle=x"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var output, diagnostics bytes.Buffer
			if got := Run(args, panicReader{}, &output, &diagnostics); got != 2 {
				t.Fatalf("Run(%q) = %d, want 2", args, got)
			}
			if output.Len() != 0 || !strings.HasPrefix(diagnostics.String(), "pipewisp: ") {
				t.Fatalf("stdout=%q stderr=%q", output.String(), diagnostics.String())
			}
		})
	}
}
