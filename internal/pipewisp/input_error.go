package pipewisp

// This file separates stdin read errors from stdout write errors, so only a
// failed write to stdout is judged a downstream disconnect (SPEC §4, §12.2 Q-15).

import (
	"errors"
	"io"
)

// inputError marks an error returned by a read from stdin. io.Copy and Observe
// return read and write errors through the same value, and a stdin EPIPE (or
// Windows broken-pipe error) says nothing about the consumer of stdout. The
// wrapper keeps the message and the cause, so diagnostics and errors.Is are
// unchanged.
type inputError struct {
	err error
}

func (e *inputError) Error() string { return e.err.Error() }

func (e *inputError) Unwrap() error { return e.err }

// tagInputError marks err as a stdin read error. io.EOF is not a failure, and
// callers compare it by identity, so it passes through unchanged.
func tagInputError(err error) error {
	if err == nil || err == io.EOF {
		return err
	}
	return &inputError{err: err}
}

// outputWriter remembers the error of a failed write to stdout, so the copy
// result can be attributed to the read side or the write side without wrapping
// the source reader.
type outputWriter struct {
	io.Writer
	err error
}

func (w *outputWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil {
		w.err = err
	}
	return n, err
}

// copyError tags a broken-pipe error that did not come from a write to stdout
// as an input error. io.Copy returns a write error as is, so an error that is
// not the recorded write error was returned by a read.
func (w *outputWriter) copyError(err error) error {
	if err == nil || !isBrokenPipe(err) || (w.err != nil && errors.Is(err, w.err)) {
		return err
	}
	return tagInputError(err)
}

// isDownstreamDisconnect reports whether err means the reader of stdout went
// away. It must be applied to stream errors only after separating input
// errors, which never count.
func isDownstreamDisconnect(err error) bool {
	var input *inputError
	return !errors.As(err, &input) && isBrokenPipe(err)
}

// writeChunk writes data in one call and reports a short count as an error,
// because some writers return n < len(data) with a nil error.
func writeChunk(out io.Writer, data []byte) error {
	n, err := out.Write(data)
	if err != nil {
		return err
	}
	if n < 0 || n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}
