package pipewisp

// This file lets process tests expire a hook only after observing readiness.

import (
	"io"
	"sync"
	"testing"
	"time"
)

func startHookWithControlledTimeout(t *testing.T, command string, diagnostics io.Writer, timeout time.Duration, sideEffect func(bool, string)) (<-chan error, func()) {
	t.Helper()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	expire := sync.OnceFunc(func() { timer.Reset(0) })
	done := make(chan error, 1)
	t.Cleanup(func() {
		expire()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("hook did not stop during timeout cleanup")
		}
		timer.Stop()
	})
	go func() {
		defer close(done)
		done <- executeHookObservedWithTimer(command, hookContext{event: "ready"}, diagnostics, timeout, nil, nil, sideEffect, false, func(time.Duration) *time.Timer { return timer })
	}()
	return done, expire
}
