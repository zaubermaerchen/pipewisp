//go:build windows

package pipewisp

// This file verifies that Windows broken-pipe errors count as a downstream
// disconnect on stdout writes but not on stdin reads.

import (
	"syscall"
	"testing"
)

func TestWindowsBrokenPipeErrorsAreDownstreamOnlyForOutput(t *testing.T) {
	for _, err := range []error{syscall.ERROR_BROKEN_PIPE, windowsErrorNoData, syscall.EPIPE} {
		if !isDownstreamDisconnect(err) {
			t.Errorf("isDownstreamDisconnect(%v) = false, want true", err)
		}
		if isDownstreamDisconnect(tagInputError(err)) {
			t.Errorf("isDownstreamDisconnect(tagged %v) = true, want false", err)
		}
	}
}
