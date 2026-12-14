package pipewisp

// This file verifies the transparent tagging of stdin read errors.

import (
	"errors"
	"io"
	"syscall"
	"testing"
)

func TestInputErrorKeepsMessageAndCause(t *testing.T) {
	cause := errors.New("boom")
	err := tagInputError(cause)
	if err.Error() != "boom" || !errors.Is(err, cause) {
		t.Fatalf("tagInputError() = %v, want transparent wrapper", err)
	}
	if isDownstreamDisconnect(tagInputError(syscall.EPIPE)) {
		t.Fatal("tagged EPIPE judged a downstream disconnect")
	}
	if !isDownstreamDisconnect(syscall.EPIPE) {
		t.Fatal("plain EPIPE not judged a downstream disconnect")
	}
	if tagInputError(io.EOF) != io.EOF || tagInputError(nil) != nil {
		t.Fatal("tagInputError() must pass io.EOF and nil through unchanged")
	}
}
