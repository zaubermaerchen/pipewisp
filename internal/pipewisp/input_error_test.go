package pipewisp

// This file verifies that an error returned by a stdin read is never judged a
// downstream disconnect, in both the plain copy path and the --idle path.

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
)

// failingInput returns data, if any, and then err, without ever reporting EOF.
type failingInput struct {
	data []byte
	err  error
}

func (input *failingInput) Read(p []byte) (int, error) {
	if len(input.data) > 0 {
		n := copy(p, input.data)
		input.data = input.data[n:]
		return n, nil
	}
	return 0, input.err
}

func TestRunStdinReadErrorIsNotDownstreamDisconnect(t *testing.T) {
	// syscall.EPIPE is a downstream disconnect on every platform, including Windows.
	for _, tt := range []struct {
		name string
		args []string
	}{
		{"plain", nil},
		{"verbose", []string{"--verbose"}},
		{"on-first-data", []string{"--on-first-data", "exit 0"}},
		{"idle", []string{"--idle", "1h", "--verbose"}},
	} {
		for _, withData := range []bool{false, true} {
			name := tt.name + "/no data"
			var data []byte
			if withData {
				name, data = tt.name+"/after data", []byte("data")
			}
			t.Run(name, func(t *testing.T) {
				var output, diagnostics bytes.Buffer
				input := &failingInput{data: data, err: syscall.EPIPE}
				if got := Run(tt.args, input, &output, &diagnostics); got != 1 {
					t.Fatalf("Run(%q) = %d, want 1; stderr=%q", tt.args, got, diagnostics.String())
				}
				if output.String() != string(data) {
					t.Fatalf("stdout = %q, want %q", output.String(), data)
				}
				if !strings.Contains(diagnostics.String(), syscall.EPIPE.Error()) {
					t.Fatalf("stderr = %q, want a diagnostic naming the read error", diagnostics.String())
				}
			})
		}
	}
}

func TestRunStdinReadErrorReasonIsIOError(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
	}{
		{"plain", nil},
		{"idle", []string{"--idle", "1h"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output, diagnostics bytes.Buffer
			args := append([]string{"--verbose"}, tt.args...)
			if got := Run(args, &failingInput{err: syscall.EPIPE}, &output, &diagnostics); got != 1 {
				t.Fatalf("Run(%q) = %d, want 1", args, got)
			}
			if got := diagnostics.String(); !strings.Contains(got, "reason=io-error") || strings.Contains(got, "reason=broken-pipe") {
				t.Fatalf("stderr = %q, want shutdown reason io-error", got)
			}
		})
	}
}

func TestRunStdoutEPIPEIsStillDownstreamDisconnect(t *testing.T) {
	for _, args := range [][]string{nil, {"--idle", "1h", "--verbose"}} {
		var diagnostics bytes.Buffer
		input := strings.NewReader("data")
		if got := Run(args, input, errorWriter{err: syscall.EPIPE}, &diagnostics); got != 0 {
			t.Fatalf("Run(%q) = %d, want 0; stderr=%q", args, got, diagnostics.String())
		}
	}
}

// writerToInput is a stdin whose WriteTo takes io.Copy's WriterTo fast path on
// the plain copy path. writeTo decides what the fast path does with the sink.
type writerToInput struct {
	writeTo func(w io.Writer) (int64, error)
}

func (input writerToInput) Read([]byte) (int, error) {
	return 0, &os.PathError{Op: "read", Path: "stdin", Err: syscall.EPIPE}
}

func (input writerToInput) WriteTo(w io.Writer) (int64, error) {
	return input.writeTo(w)
}

// The plain copy path without --verbose keeps the source's WriterTo fast path;
// --verbose observes the stream and reads through Read instead.
func TestPlainWriterToReadEPIPEIsInputError(t *testing.T) {
	input := writerToInput{writeTo: func(io.Writer) (int64, error) {
		return 0, &os.PathError{Op: "read", Path: "stdin", Err: syscall.EPIPE}
	}}
	var output, diagnostics bytes.Buffer
	if got := Run(nil, input, &output, &diagnostics); got != 1 {
		t.Fatalf("Run() = %d, want 1; stderr=%q", got, diagnostics.String())
	}
	if output.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", output.String())
	}
	if got := diagnostics.String(); !strings.Contains(got, syscall.EPIPE.Error()) {
		t.Fatalf("stderr = %q, want a diagnostic naming the read error", got)
	}
}

func TestPlainWriterToStdoutEPIPEIsDownstreamDisconnect(t *testing.T) {
	input := writerToInput{writeTo: func(w io.Writer) (int64, error) {
		n, err := w.Write([]byte("data"))
		if err != nil {
			return int64(n), fmt.Errorf("write from stdin: %w", err)
		}
		return int64(n), nil
	}}
	var diagnostics bytes.Buffer
	if got := Run(nil, input, errorWriter{err: syscall.EPIPE}, &diagnostics); got != 0 {
		t.Fatalf("Run() = %d, want 0; stderr=%q", got, diagnostics.String())
	}
}
