//go:build !windows

package pipewisp

// This file tests signal handling while an idle hook is running.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zaubermaerchen/khsier"
)

func TestIdleSignalDuringHookSkipsNewResume(t *testing.T) {
	for _, tt := range []struct {
		name   string
		signal os.Signal
		status int
	}{
		{name: "interrupt", signal: os.Interrupt, status: 130},
		{name: "hangup", signal: syscall.SIGHUP, status: 129},
	} {
		t.Run(tt.name, func(t *testing.T) {
			directory := t.TempDir()
			started := filepath.Join(directory, "idle.started")
			resumed := filepath.Join(directory, "resume.marker")
			onIdle := "printf x > " + unixQuote(started) + "; sleep 1"
			onResume := "printf x > " + unixQuote(resumed)
			signals := make(chan os.Signal, 1)
			tracker := &signalTracker{signals: signals}
			config := options{
				idle:        5 * time.Millisecond,
				idleSet:     true,
				onIdle:      onIdle,
				onIdleSet:   true,
				onResume:    onResume,
				onResumeSet: true,
			}
			reader, writer := io.Pipe()
			defer writer.Close()
			writerDone := make(chan struct{})
			go func() {
				_, _ = writer.Write([]byte("a"))
				close(writerDone)
			}()

			completed := make(chan completion, 1)
			var diagnostics bytes.Buffer
			go func() {
				state := newLifecycleState()
				asyncHooks := newAsyncHookManager(&diagnostics)
				defer asyncHooks.stopAndWait()
				hooks := &hookRunner{opts: config, diagnostics: asyncHooks.diagnostics, tracker: tracker}
				completed <- runIdleCopy(config, reader, state.writer(io.Discard), hooks, state, asyncHooks)
			}()
			waitForFile(t, started)
			signals <- tt.signal

			var done completion
			select {
			case done = <-completed:
			case <-time.After(3 * time.Second):
				t.Fatal("idle copy did not finish after signal during hook")
			}
			if done.signal != tt.signal {
				t.Fatalf("runIdleCopy() signal = %v, want %v", done.signal, tt.signal)
			}
			if got := finishCompletion(done, nil, &diagnostics); got != tt.status {
				t.Fatalf("finishCompletion() status = %d, want %d", got, tt.status)
			}
			select {
			case <-writerDone:
			case <-time.After(time.Second):
				t.Fatal("pipe writer did not finish")
			}
			if _, err := os.Stat(resumed); !os.IsNotExist(err) {
				t.Fatalf("resume marker exists after signal: err = %v", err)
			}
		})
	}
}

func TestIdleSignalDuringFirstDataHookWaitsBeforeShutdown(t *testing.T) {
	for _, tt := range []struct {
		name   string
		signal os.Signal
		status int
	}{
		{name: "interrupt", signal: os.Interrupt, status: 130},
		{name: "hangup", signal: syscall.SIGHUP, status: 129},
	} {
		t.Run(tt.name, func(t *testing.T) {
			directory := t.TempDir()
			started := filepath.Join(directory, "first.started")
			done := filepath.Join(directory, "first.done")
			events := filepath.Join(directory, "events")
			onFirstData := "printf x > " + unixQuote(started) + "; sleep 1; printf x > " + unixQuote(done) + "; printf first >> " + unixQuote(events)
			shutdown := "printf shutdown >> " + unixQuote(events)
			signals := make(chan os.Signal, 1)
			tracker := &signalTracker{signals: signals}
			config := options{
				idle:           time.Hour,
				idleSet:        true,
				onFirstData:    onFirstData,
				onFirstDataSet: true,
			}
			reader, writer := io.Pipe()
			defer writer.Close()
			writerDone := make(chan struct{})
			go func() {
				_, _ = writer.Write([]byte("input"))
				close(writerDone)
			}()

			completed := make(chan completion, 1)
			var diagnostics bytes.Buffer
			go func() {
				state := newLifecycleState()
				asyncHooks := newAsyncHookManager(&diagnostics)
				defer asyncHooks.stopAndWait()
				hooks := &hookRunner{opts: config, diagnostics: asyncHooks.diagnostics, tracker: tracker}
				completed <- runIdleCopy(config, reader, state.writer(io.Discard), hooks, state, asyncHooks)
			}()
			waitForFile(t, started)
			signals <- tt.signal

			var doneCompletion completion
			select {
			case doneCompletion = <-completed:
			case <-time.After(3 * time.Second):
				t.Fatal("idle copy did not finish after signal during first-data hook")
			}
			if doneCompletion.signal != tt.signal {
				t.Fatalf("runIdleCopy() signal = %v, want %v", doneCompletion.signal, tt.signal)
			}
			status := finishCompletion(doneCompletion, func() error {
				hooks := &hookRunner{diagnostics: &diagnostics}
				return hooks.run("on-shutdown", shutdown, hookContext{event: "shutdown"})
			}, &diagnostics)
			if status != tt.status {
				t.Fatalf("finishCompletion() status = %d, want %d", status, tt.status)
			}
			select {
			case <-writerDone:
			case <-time.After(time.Second):
				t.Fatal("pipe writer did not finish")
			}
			if _, err := os.Stat(done); !os.IsNotExist(err) {
				t.Fatalf("first-data completion marker exists after signal: err = %v", err)
			}
			if got, want := readMarker(t, events), "shutdown"; got != want {
				t.Fatalf("first-data/shutdown markers = %q, want %q", got, want)
			}
		})
	}
}

func TestIdleSignalDuringResumeHookPreservesPriorData(t *testing.T) {
	for _, tt := range []struct {
		name   string
		signal os.Signal
		status int
	}{
		{name: "interrupt", signal: os.Interrupt, status: 130},
		{name: "hangup", signal: syscall.SIGHUP, status: 129},
	} {
		t.Run(tt.name, func(t *testing.T) {
			directory := t.TempDir()
			idleStarted := filepath.Join(directory, "idle.started")
			resumeStarted := filepath.Join(directory, "resume.started")
			input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
			signals := make(chan os.Signal, 1)
			tracker := &signalTracker{signals: signals}
			config := options{
				idle:        5 * time.Millisecond,
				idleSet:     true,
				onIdle:      "printf x > " + unixQuote(idleStarted),
				onIdleSet:   true,
				onResume:    "printf x > " + unixQuote(resumeStarted) + "; sleep 1",
				onResumeSet: true,
			}
			var output, diagnostics bytes.Buffer
			completed := make(chan completion, 1)
			go func() {
				state := newLifecycleState()
				asyncHooks := newAsyncHookManager(&diagnostics)
				defer asyncHooks.stopAndWait()
				hooks := &hookRunner{opts: config, diagnostics: asyncHooks.diagnostics, tracker: tracker}
				completed <- runIdleCopy(config, input, state.writer(&output), hooks, state, asyncHooks)
			}()

			waitForFile(t, idleStarted)
			input.releaseSecond()
			waitForFile(t, resumeStarted)
			signals <- tt.signal

			var done completion
			select {
			case done = <-completed:
			case <-time.After(3 * time.Second):
				t.Fatal("idle copy did not finish after signal during resume hook")
			}
			if done.signal != tt.signal {
				t.Fatalf("runIdleCopy() signal = %v, want %v", done.signal, tt.signal)
			}
			if got := finishCompletion(done, nil, &diagnostics); got != tt.status {
				t.Fatalf("finishCompletion() status = %d, want %d", got, tt.status)
			}
			if got, want := output.String(), "a"; got != want {
				t.Fatalf("output = %q, want %q", got, want)
			}
		})
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("file %q was not created", path)
		}
	}
}

// signalOnWrite records a termination signal in the tracker when a diagnostic
// line containing marker is written, which places the signal between the
// event record and the start of an async hook.
type signalOnWrite struct {
	marker  string
	tracker *signalTracker
	buffer  bytes.Buffer
}

func (w *signalOnWrite) Write(p []byte) (int, error) {
	n, err := w.buffer.Write(p)
	if strings.Contains(string(p), w.marker) {
		w.tracker.remember(syscall.SIGTERM)
	}
	return n, err
}

// TestAsyncHooksDoNotStartAfterTermination requires the async idle and resume
// hooks to observe a recorded termination before they start, as the sync
// branches do.
func TestAsyncHooksDoNotStartAfterTermination(t *testing.T) {
	for _, tt := range []struct {
		name   string
		event  khsier.Event
		marker string
		opts   options
	}{
		{name: "on-idle.async", event: khsier.Event{Kind: khsier.EventIdle}, marker: "event=idle",
			opts: options{onIdleAsyncSet: true, onIdleAsync: "true"}},
		{name: "on-resume.async", event: khsier.Event{Kind: khsier.EventResume}, marker: "event=resume",
			opts: options{onResumeAsyncSet: true, onResumeAsync: "true"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tracker := &signalTracker{signals: make(chan os.Signal, 1)}
			sink := &signalOnWrite{marker: tt.marker, tracker: tracker}
			reporter := newVerboseReporter(sink, true)
			tt.opts.verbose = true
			asyncHooks := newAsyncHookManager(reporter)
			defer asyncHooks.stopAndWait()
			runner := &idleCopyRunner{
				opts: tt.opts, diagnostics: reporter, tracker: tracker, state: newLifecycleState(),
				stream:     &idleObservedStream{in: strings.NewReader(""), writer: newIdleWritePump(io.Discard), tracker: tracker},
				hooks:      &hookRunner{opts: tt.opts, diagnostics: reporter, tracker: tracker},
				asyncHooks: asyncHooks,
			}
			if runner.handleEvent(tt.event) {
				t.Fatal("handleEvent() = true, want false after termination")
			}
			if strings.Contains(sink.buffer.String(), "state=start") {
				t.Fatalf("diagnostics = %q, want no async hook start after termination", sink.buffer.String())
			}
		})
	}
}
