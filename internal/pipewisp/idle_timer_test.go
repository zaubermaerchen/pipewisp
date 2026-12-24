package pipewisp

// This file tests how stream reads and writes affect the idle timer.

import (
	"bytes"
	"io"
	"sync"
	"testing"
	"time"
)

func TestIdleTimerExcludesStdoutWrite(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	writer := &blockingWriter{entered: make(chan struct{}), release: make(chan struct{})}
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:      5 * time.Millisecond,
		idleSet:   true,
		onIdle:    hookOutputCommand("idle"),
		onIdleSet: true,
	}

	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, writer, diagnostics) }()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("stdout write did not start")
	}
	// Cover several idle intervals to prove the absence of an idle transition.
	time.Sleep(25 * time.Millisecond)
	select {
	case event := <-events:
		t.Fatalf("idle hook ran during stdout write: %q", event)
	default:
	}
	close(writer.release)
	waitForEvent(t, events, "idle")
	input.releaseSecond()

	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
}

func TestIdleZeroLengthReadBeforeDataDoesNotStartTimer(t *testing.T) {
	input := &zeroThenGatedReader{data: []byte("data"), ready: make(chan struct{}), secondReadEntered: make(chan struct{})}
	var release sync.Once
	defer release.Do(func() { close(input.ready) })
	var output bytes.Buffer
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:      5 * time.Millisecond,
		idleSet:   true,
		onIdle:    hookOutputCommand("idle"),
		onIdleSet: true,
	}
	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()
	select {
	case <-input.secondReadEntered:
	case <-time.After(time.Second):
		t.Fatal("second read did not start after zero-length result")
	}
	// Cover several idle intervals to prove the absence of an idle transition.
	time.Sleep(25 * time.Millisecond)
	select {
	case event := <-events:
		t.Fatalf("idle hook ran before first non-empty read: %q", event)
	default:
	}
	release.Do(func() { close(input.ready) })
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	if got, want := output.String(), "data"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
}

func TestIdleZeroLengthReadAfterDataDoesNotResetTimeout(t *testing.T) {
	input := &activeZeroThenGatedReader{ready: make(chan struct{})}
	var output bytes.Buffer
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:      10 * time.Millisecond,
		idleSet:   true,
		onIdle:    hookOutputCommand("idle"),
		onIdleSet: true,
	}
	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()
	waitForEvent(t, events, "idle")
	close(input.ready)
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	if got, want := output.String(), "a"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
}

func TestIdleDataArrivalResetsTimeout(t *testing.T) {
	const idle = 200 * time.Millisecond
	input := &threeStageReader{
		stages:      [][]byte{[]byte("a"), []byte("b"), []byte("c")},
		gates:       []chan struct{}{nil, make(chan struct{}), make(chan struct{})},
		readEntered: []chan struct{}{nil, make(chan struct{}), make(chan struct{})},
	}
	var releaseSecond, releaseThird sync.Once
	defer releaseSecond.Do(func() { close(input.gates[1]) })
	defer releaseThird.Do(func() { close(input.gates[2]) })
	var output bytes.Buffer
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:      idle,
		verbose:   true,
		idleSet:   true,
		onIdle:    hookOutputCommand("idle"),
		onIdleSet: true,
	}
	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()
	select {
	case <-input.readEntered[1]:
	case <-time.After(time.Second):
		t.Fatal("second read did not start after first chunk")
	}
	waitForEvent(t, events, "type=event event=first-data")
	// Consume half the first idle window before delivering fresh data. The
	// negative window then crosses its old deadline but not the reset deadline.
	select {
	case event := <-events:
		t.Fatalf("unexpected event before second chunk: %q", event)
	case <-time.After(idle / 2):
	}
	releaseSecond.Do(func() { close(input.gates[1]) })
	select {
	case <-input.readEntered[2]:
	case <-time.After(time.Second):
		t.Fatal("third read did not start after second chunk")
	}
	select {
	case event := <-events:
		t.Fatalf("idle hook ran before reset timeout: %q", event)
	case <-time.After(3 * idle / 4):
	}
	waitForEvent(t, events, "idle")
	releaseThird.Do(func() { close(input.gates[2]) })
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	if got, want := output.String(), "abc"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
}

type zeroThenGatedReader struct {
	data              []byte
	ready             chan struct{}
	secondReadEntered chan struct{}
	calls             int
}

func (r *zeroThenGatedReader) Read(p []byte) (int, error) {
	r.calls++
	if r.calls == 1 {
		return 0, nil
	}
	if r.calls == 2 {
		if r.secondReadEntered != nil {
			close(r.secondReadEntered)
		}
		<-r.ready
		return copy(p, r.data), nil
	}
	return 0, io.EOF
}

type activeZeroThenGatedReader struct {
	ready chan struct{}
	calls int
}

func (r *activeZeroThenGatedReader) Read(p []byte) (int, error) {
	r.calls++
	switch r.calls {
	case 1:
		return copy(p, []byte("a")), nil
	case 2:
		return 0, nil
	case 3:
		<-r.ready
		return 0, io.EOF
	default:
		return 0, io.EOF
	}
}
