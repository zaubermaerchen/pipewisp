package pipewisp

// This file tests hook execution, ordering, and failures during idle and resume transitions.

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIdleHooksRunAroundResumeBeforeData(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	var output bytes.Buffer
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:        5 * time.Millisecond,
		idleSet:     true,
		onIdle:      hookOutputCommand("idle"),
		onIdleSet:   true,
		onResume:    hookOutputCommand("resume"),
		onResumeSet: true,
	}

	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()

	if got := waitForEvent(t, events, "idle"); !strings.Contains(got, "idle") {
		t.Fatalf("idle diagnostic = %q, want idle hook output", got)
	}
	input.releaseSecond()

	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	if got, want := output.String(), "ab"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}

	var observed []string
	for {
		select {
		case event := <-events:
			observed = append(observed, event)
		default:
			if !containsEvent(observed, "resume") {
				t.Fatalf("hook events = %#v, want resume", observed)
			}
			return
		}
	}
}

func TestIdleHookFailureKeepsCopyingAndSetsFinalStatus(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	var output bytes.Buffer
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:        5 * time.Millisecond,
		idleSet:     true,
		onIdle:      failingHookCommand("idle"),
		onIdleSet:   true,
		onResume:    hookOutputCommand("resume"),
		onResumeSet: true,
	}

	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()
	waitForEvent(t, events, "on-idle hook failed")
	input.releaseSecond()

	select {
	case status := <-done:
		if status != 1 {
			t.Fatalf("runWithOptions() exit code = %d, want 1", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	if got, want := output.String(), "ab"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
}

func TestResumeHookFailureKeepsDataAndSetsFinalStatus(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	var output bytes.Buffer
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:        5 * time.Millisecond,
		idleSet:     true,
		onIdle:      hookOutputCommand("idle"),
		onIdleSet:   true,
		onResume:    failingHookCommand("resume"),
		onResumeSet: true,
	}

	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()
	waitForEvent(t, events, "idle")
	input.releaseSecond()
	waitForEvent(t, events, "on-resume hook failed")

	select {
	case status := <-done:
		if status != 1 {
			t.Fatalf("runWithOptions() exit code = %d, want 1", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	if got, want := output.String(), "ab"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
}

func TestIdleEOFDoesNotRunResumeHook(t *testing.T) {
	input := &gatedEOFReader{first: []byte("a"), eofReady: make(chan struct{})}
	var output bytes.Buffer
	events := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:        5 * time.Millisecond,
		idleSet:     true,
		onIdle:      hookOutputCommand("idle"),
		onIdleSet:   true,
		onResume:    hookOutputCommand("resume"),
		onResumeSet: true,
	}

	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()
	waitForEvent(t, events, "idle")
	input.releaseEOF()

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
	for {
		select {
		case event := <-events:
			if strings.Contains(event, "resume") {
				t.Fatalf("resume hook event = %q, EOF must not trigger resume", event)
			}
		default:
			return
		}
	}
}

func TestIdleFirstDataHookPrecedesFirstWrite(t *testing.T) {
	input := dataEOFReader{data: []byte("first")}
	events := make(chan string, 16)
	output := &eventChannelWriter{label: "output", events: events}
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:           time.Hour,
		idleSet:        true,
		onFirstData:    hookOutputCommand("first-data"),
		onFirstDataSet: true,
	}

	if got := runWithOptions(config, &input, output, diagnostics); got != 0 {
		t.Fatalf("runWithOptions() exit code = %d, want 0", got)
	}
	var observed []string
	for {
		select {
		case event := <-events:
			observed = append(observed, event)
		default:
			firstDataIndex := eventIndex(observed, "diagnostics:first-data")
			writeIndex := eventIndex(observed, "output:first")
			if firstDataIndex < 0 || writeIndex < 0 || firstDataIndex > writeIndex {
				t.Fatalf("event order = %#v, want first-data before first write", observed)
			}
			return
		}
	}
}

func TestIdleFirstDataHookFailureWritesOnlyFirstChunkAndRunsShutdown(t *testing.T) {
	input := &shortReadReader{chunks: [][]byte{[]byte("first"), []byte("later")}}
	var output bytes.Buffer
	var diagnostics bytes.Buffer
	config := options{
		idle:           time.Hour,
		idleSet:        true,
		onFirstData:    failingHookCommand("first-data"),
		onFirstDataSet: true,
		onShutdown:     hookOutputCommand("shutdown"),
		onShutdownSet:  true,
	}

	if got := runWithOptions(config, input, &output, &diagnostics); got != 1 {
		t.Fatalf("runWithOptions() exit code = %d, want 1", got)
	}
	if got, want := output.String(), "first"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
	cleanDiagnostics := strings.ReplaceAll(diagnostics.String(), "\r", "")
	if !strings.Contains(cleanDiagnostics, "on-first-data hook failed") {
		t.Fatalf("diagnostics = %q, want first-data hook failure", diagnostics.String())
	}
	if !strings.Contains(cleanDiagnostics, "shutdown") {
		t.Fatalf("diagnostics = %q, want shutdown hook output", diagnostics.String())
	}
}

func TestIdleFirstDataAndResumeLifecycleOrder(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	events := make(chan string, 16)
	output := &eventChannelWriter{label: "output", events: events}
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:           5 * time.Millisecond,
		idleSet:        true,
		onFirstData:    hookOutputCommand("first-data"),
		onFirstDataSet: true,
		onIdle:         hookOutputCommand("idle"),
		onIdleSet:      true,
		onResume:       hookOutputCommand("resume"),
		onResumeSet:    true,
	}

	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, output, diagnostics) }()
	waitForEvent(t, events, "diagnostics:first-data")
	waitForEvent(t, events, "output:a")
	waitForEvent(t, events, "diagnostics:idle")
	input.releaseSecond()
	waitForEvent(t, events, "diagnostics:resume")
	waitForEvent(t, events, "output:b")

	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
}

func TestIdleOnlyHookRunsWithoutResumeHook(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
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
	if got, want := output.String(), "ab"; got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
	for {
		select {
		case event := <-events:
			if strings.Contains(event, "resume") {
				t.Fatalf("resume hook event = %q, on-idle-only mode must not resume", event)
			}
		default:
			return
		}
	}
}

func TestResumeOnlyHookRunsAfterIdle(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	var release sync.Once
	defer release.Do(input.releaseSecond)
	var output, diagnosticOutput bytes.Buffer
	events := make(chan string, 16)
	diagnostics := io.MultiWriter(&diagnosticOutput, &eventChannelWriter{label: "diagnostics", events: events})
	config := options{
		idle:        5 * time.Millisecond,
		idleSet:     true,
		verbose:     true,
		onResume:    hookOutputCommand("resume"),
		onResumeSet: true,
	}
	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, &output, diagnostics) }()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
waitForIdle:
	for {
		select {
		case event := <-events:
			if strings.Contains(event, "type=hook event=idle") {
				t.Fatalf("on-idle hook ran in resume-only mode: %q", event)
			}
			if strings.Contains(event, "type=event event=idle ") {
				break waitForIdle
			}
		case <-deadline.C:
			t.Fatal("idle transition did not occur before releasing data")
		}
	}
	release.Do(input.releaseSecond)
	waitForEvent(t, events, "diagnostics:resume")
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	if strings.Contains(diagnosticOutput.String(), "type=hook event=idle") {
		t.Fatalf("on-idle hook ran in resume-only mode: %q", diagnosticOutput.String())
	}
}

func TestIdleMultipleCyclesRunHooksOncePerTransition(t *testing.T) {
	input := &threeStageReader{
		stages: [][]byte{[]byte("a"), []byte("b"), []byte("c"), nil},
		gates:  []chan struct{}{nil, make(chan struct{}), make(chan struct{}), nil},
	}
	events := make(chan string, 32)
	output := &eventChannelWriter{label: "output", events: events}
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:        5 * time.Millisecond,
		idleSet:     true,
		onIdle:      hookOutputCommand("idle"),
		onIdleSet:   true,
		onResume:    hookOutputCommand("resume"),
		onResumeSet: true,
	}
	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, output, diagnostics) }()
	waitForEvent(t, events, "idle")
	close(input.gates[1])
	waitForEvent(t, events, "resume")
	waitForEvent(t, events, "idle")
	close(input.gates[2])
	waitForEvent(t, events, "resume")
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
}

func TestIdleResumeHookPrecedesDataWrite(t *testing.T) {
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	events := make(chan string, 16)
	output := &eventChannelWriter{label: "output", events: events}
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}
	config := options{
		idle:        5 * time.Millisecond,
		idleSet:     true,
		onIdle:      hookOutputCommand("idle"),
		onIdleSet:   true,
		onResume:    hookOutputCommand("resume"),
		onResumeSet: true,
	}
	done := make(chan int, 1)
	go func() { done <- runWithOptions(config, input, output, diagnostics) }()
	waitForEvent(t, events, "idle")
	close(input.secondReady)
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("runWithOptions() exit code = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions() did not finish")
	}
	var observed []string
	for {
		select {
		case event := <-events:
			observed = append(observed, event)
		default:
			resumeIndex := eventIndex(observed, "diagnostics:resume")
			dataIndex := eventIndex(observed, "output:b")
			if resumeIndex < 0 || dataIndex < 0 || resumeIndex > dataIndex {
				t.Fatalf("event order = %#v, want resume before data", observed)
			}
			return
		}
	}
}

func TestIdleFirstDataFailureDoesNotObserveAnotherIdleWindow(t *testing.T) {
	for i := 0; i < 100; i++ {
		input := &shortReadReader{chunks: [][]byte{[]byte("first"), []byte("later")}}
		config := options{idle: time.Nanosecond, idleSet: true, onFirstDataSet: true, onFirstData: failingHookCommand("first"), onIdleSet: true, onIdle: failingHookCommand("idle")}
		var diagnostics bytes.Buffer
		status := runWithOptions(config, input, io.Discard, &diagnostics)
		if status != 1 || !strings.Contains(diagnostics.String(), "on-first-data hook failed") || strings.Contains(diagnostics.String(), "on-idle hook failed") || input.index != 1 {
			t.Fatalf("iteration %d: status = %d, diagnostics = %q, reads = %d", i, status, diagnostics.String(), input.index)
		}
	}
}

func TestIdleIgnoredFirstDataHookFailureContinuesCopy(t *testing.T) {
	input := &shortReadReader{chunks: [][]byte{[]byte("first"), []byte("later")}}
	var output, diagnostics bytes.Buffer
	config := options{
		idle: time.Hour, idleSet: true,
		onFirstData: failingHookCommand("first-data"), onFirstDataSet: true,
		ignoreHookErrors: true,
	}
	if status := runWithOptions(config, input, &output, &diagnostics); status != 0 {
		t.Fatalf("exit code = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}
	if output.String() != "firstlater" || input.index != 2 {
		t.Fatalf("output = %q, reads = %d", output.String(), input.index)
	}
	if !strings.Contains(diagnostics.String(), "on-first-data hook failed") {
		t.Fatalf("diagnostics = %q, want ignored hook failure", diagnostics.String())
	}
}
