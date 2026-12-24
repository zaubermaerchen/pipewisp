package pipewisp

// This file tests idle-mode stream copying, including I/O errors and interrupted writes.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestIdleSignalReturnsWhileStdoutWriteBlocked(t *testing.T) {
	signals := make(chan os.Signal, 1)
	tracker := &signalTracker{signals: signals}
	writer := &signalBlockingWriter{
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
		finished: make(chan struct{}),
	}
	config := options{
		idle:      time.Hour,
		idleSet:   true,
		onIdle:    "true",
		onIdleSet: true,
	}
	completed := make(chan completion, 1)
	go func() {
		state := newLifecycleState()
		asyncHooks := newAsyncHookManager(io.Discard)
		defer asyncHooks.stopAndWait()
		hooks := &hookRunner{opts: config, diagnostics: asyncHooks.diagnostics, tracker: tracker}
		completed <- runIdleCopy(config, strings.NewReader("a"), state.writer(writer), hooks, state, asyncHooks)
	}()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("stdout write did not start")
	}
	signals <- os.Interrupt

	var done completion
	select {
	case done = <-completed:
	case <-time.After(250 * time.Millisecond):
		close(writer.release)
		<-writer.finished
		t.Fatal("idle copy waited for blocked stdout write after signal")
	}
	close(writer.release)
	select {
	case <-writer.finished:
	case <-time.After(time.Second):
		t.Fatal("stdout write worker did not finish after release")
	}
	if done.signal != os.Interrupt {
		t.Fatalf("runIdleCopy() signal = %v, want %v", done.signal, os.Interrupt)
	}
}

func TestIdleInputReadStartsAndCompletes(t *testing.T) {
	reader := &blockingReadStartReader{called: make(chan struct{}), release: make(chan struct{})}
	released := false
	defer func() {
		if !released {
			close(reader.release)
		}
	}()
	done := make(chan int, 1)
	go func() {
		done <- runWithOptions(options{idle: time.Hour, idleSet: true}, reader, io.Discard, io.Discard)
	}()
	select {
	case <-reader.called:
	case <-time.After(time.Second):
		t.Fatal("input read did not start")
	}
	close(reader.release)
	released = true
	select {
	case result := <-done:
		if result != 0 {
			t.Fatalf("status = %d", result)
		}
	case <-time.After(time.Second):
		t.Fatal("input EOF did not complete copy")
	}
}

func TestIdleCopyReusesReadBuffer(t *testing.T) {
	reader := &recordingReader{remaining: 2}
	status := runWithOptions(options{idle: time.Hour, idleSet: true}, reader, io.Discard, io.Discard)
	if status != 0 {
		t.Fatalf("status = %d", status)
	}
	if len(reader.buffers) != 2 {
		t.Fatalf("read calls = %d, want 2", len(reader.buffers))
	}
	if &reader.buffers[0][0] != &reader.buffers[1][0] {
		t.Fatal("copy allocated a new buffer for the second read")
	}
}

func TestIdleWritePumpReusesSingleWorker(t *testing.T) {
	writer := &oneByteWriter{}
	pump := newIdleWritePump(writer)
	defer pump.stopWriting()

	chunks := [][]byte{[]byte("first"), []byte("second"), []byte("third")}
	for _, chunk := range chunks {
		if !pump.request(chunk) {
			t.Fatal("idle write pump stopped before request")
		}
		select {
		case err := <-pump.results:
			if err != nil {
				t.Fatalf("idle write pump error = %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("idle write pump did not publish write result")
		}
	}
	if got, want := writer.output.String(), "firstsecondthird"; got != want {
		t.Fatalf("idle write output = %q, want %q", got, want)
	}
}

func TestIdleDataWithEOFIsCopiedWithoutResume(t *testing.T) {
	input := dataEOFReader{data: []byte{0x00, 0x80, 0xff}}
	var output bytes.Buffer
	var diagnostics bytes.Buffer
	config := options{
		idle:        time.Hour,
		idleSet:     true,
		onResume:    hookOutputCommand("resume"),
		onResumeSet: true,
	}

	if got := runWithOptions(config, &input, &output, &diagnostics); got != 0 {
		t.Fatalf("runWithOptions() exit code = %d, want 0", got)
	}
	if !bytes.Equal(output.Bytes(), input.data) {
		t.Fatalf("copy output = %x, want %x", output.Bytes(), input.data)
	}
	if strings.Contains(diagnostics.String(), "resume") {
		t.Fatalf("diagnostics = %q, EOF must not trigger resume", diagnostics.String())
	}
}

func TestIdlePartialWritePreservesData(t *testing.T) {
	input := dataEOFReader{data: []byte("partial data")}
	output := &oneByteWriter{}
	config := options{idle: time.Hour, idleSet: true, onIdle: "true", onIdleSet: true}
	if got := runWithOptions(config, &input, output, io.Discard); got != 0 {
		t.Fatalf("runWithOptions() exit code = %d, want 0", got)
	}
	if got, want := output.output.String(), string(input.data); got != want {
		t.Fatalf("copy output = %q, want %q", got, want)
	}
}

func TestIdleDataAndReadErrorPreservesCompletion(t *testing.T) {
	for name, failHook := range map[string]bool{"successful-hook": false, "failing-hook": true} {
		t.Run(name, func(t *testing.T) {
			wantErr := errors.New("input unavailable")
			input := &dataAndErrorReader{data: []byte("input"), err: wantErr}
			var output, diagnostics bytes.Buffer
			config := options{idle: time.Hour, idleSet: true, onFirstDataSet: true, onFirstData: hookOutputCommand("first")}
			if failHook {
				config.onFirstData = failingHookCommand("first")
			}
			state := newLifecycleState()
			asyncHooks := newAsyncHookManager(&diagnostics)
			defer asyncHooks.stopAndWait()
			hooks := &hookRunner{opts: config, diagnostics: asyncHooks.diagnostics, tracker: &signalTracker{}}
			done := runIdleCopy(config, input, state.writer(&output), hooks, state, asyncHooks)
			if !errors.Is(done.copyErr, wantErr) || completionReason(done) != "io-error" || done.firstDataHookFailed != failHook {
				t.Fatalf("completion = %#v, reason = %q", done, completionReason(done))
			}
			if output.String() != "input" || state.bytes.Load() != 5 {
				t.Fatalf("output = %q, bytes = %d", output.String(), state.bytes.Load())
			}
		})
	}
}

func TestIdlePartialWriteErrorPreservesCompletionAndBytes(t *testing.T) {
	wantErr := errors.New("output unavailable")
	output := &partialErrorWriter{max: 2, err: wantErr}
	state := newLifecycleState()
	config := options{idle: time.Hour, idleSet: true}
	asyncHooks := newAsyncHookManager(io.Discard)
	defer asyncHooks.stopAndWait()
	hooks := &hookRunner{opts: config, diagnostics: asyncHooks.diagnostics, tracker: &signalTracker{}}
	done := runIdleCopy(config, strings.NewReader("input"), state.writer(output), hooks, state, asyncHooks)
	if !errors.Is(done.copyErr, wantErr) || completionReason(done) != "io-error" {
		t.Fatalf("completion = %#v", done)
	}
	if output.output.String() != "in" || state.bytes.Load() != 2 {
		t.Fatalf("output = %q, bytes = %d", output.output.String(), state.bytes.Load())
	}
}

func TestIdleObservedStreamRestoresIODiagnostics(t *testing.T) {
	readErr, writeErr := errors.New("original read error"), errors.New("original write error")
	unrelated := errors.New("observer error")
	tests := []struct {
		name           string
		stream         idleObservedStream
		observed, want error
	}{
		{"read", idleObservedStream{readErr: readErr}, fmt.Errorf("observer read: %w", readErr), readErr},
		{"write", idleObservedStream{writeErr: writeErr}, fmt.Errorf("observer write: %w", writeErr), writeErr},
		{"write precedes read", idleObservedStream{readErr: readErr, writeErr: writeErr}, errors.Join(readErr, writeErr), writeErr},
		{"unrelated", idleObservedStream{readErr: readErr, writeErr: writeErr}, unrelated, unrelated},
		{"no recorded errors", idleObservedStream{}, unrelated, unrelated},
		{"nil", idleObservedStream{readErr: readErr}, nil, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := test.stream.copyError(test.observed)
			if got != test.want {
				t.Errorf("copy error = %v, want original %v", got, test.want)
			}
			if got == nil {
				return
			}
			var diagnostics bytes.Buffer
			reportCopyError(&diagnostics, got)
			expected := "pipewisp: " + test.want.Error() + "\n"
			if diagnostics.String() != expected {
				t.Fatalf("diagnostics = %q, want %q", diagnostics.String(), expected)
			}
		})
	}
}

func TestIdleObservedStreamRecordsPartialWriteError(t *testing.T) {
	wantErr := errors.New("original output error")
	output := &partialErrorWriter{max: 2, err: wantErr}
	state := newLifecycleState()
	pump := newIdleWritePump(state.writer(output))
	defer pump.stopWriting()
	stream := idleObservedStream{writer: pump, tracker: &signalTracker{}}
	if _, err := stream.Write([]byte("input")); err != wantErr {
		t.Fatalf("write error = %v, want %v", err, wantErr)
	}
	if stream.writeErr != wantErr {
		t.Fatalf("recorded write error = %v, want %v", stream.writeErr, wantErr)
	}
	if output.output.String() != "in" || state.bytes.Load() != 2 {
		t.Fatalf("output = %q, bytes = %d", output.output.String(), state.bytes.Load())
	}
}

type signalBlockingWriter struct {
	entered  chan struct{}
	release  chan struct{}
	finished chan struct{}
}

func (w *signalBlockingWriter) Write(p []byte) (int, error) {
	close(w.entered)
	defer close(w.finished)
	<-w.release
	return len(p), nil
}

type blockingReadStartReader struct {
	called  chan struct{}
	release chan struct{}
}

func (r *blockingReadStartReader) Read([]byte) (int, error) {
	close(r.called)
	<-r.release
	return 0, io.EOF
}

type recordingReader struct {
	remaining int
	buffers   [][]byte
}

func (r *recordingReader) Read(p []byte) (int, error) {
	r.buffers = append(r.buffers, p)
	if r.remaining == 1 {
		r.remaining--
		return 0, io.EOF
	}
	r.remaining--
	return 1, nil
}

type dataEOFReader struct {
	data []byte
	read bool
}

func (r *dataEOFReader) Read(p []byte) (int, error) {
	if r.read {
		return 0, io.EOF
	}
	r.read = true
	return copy(p, r.data), io.EOF
}

type oneByteWriter struct {
	output bytes.Buffer
}

func (w *oneByteWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	_, _ = w.output.Write(p[:1])
	return 1, nil
}
