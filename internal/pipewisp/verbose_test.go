package pipewisp

// This file verifies verbose option parsing and lifecycle diagnostics.

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestVerboseReporterSeparatesHookOutput(t *testing.T) {
	for _, output := range []string{"", "hook\n", "hook"} {
		var diagnostics bytes.Buffer
		r := newVerboseReporter(&diagnostics, true)
		_, _ = r.Write([]byte(output))
		r.event(hookContext{event: "idle"})
		if !strings.HasSuffix(diagnostics.String(), "pipewisp: type=event event=idle bytes=0 elapsed_ms=0\n") {
			t.Fatalf("output %q produced %q", output, diagnostics.String())
		}
		if output != "" && !strings.Contains(diagnostics.String(), output+"\npipewisp:") && output != "hook\n" {
			t.Fatalf("output %q was not separated: %q", output, diagnostics.String())
		}
	}
}

func TestVerboseReporterUsesExactV03FieldOrder(t *testing.T) {
	var diagnostics bytes.Buffer
	reporter := newVerboseReporter(&diagnostics, true)
	reporter.event(hookContext{event: "resume", bytes: 12, durationMilliseconds: 34})
	reporter.event(hookContext{event: "shutdown", reason: "eof", bytes: 56, durationMilliseconds: 78})
	reporter.event(hookContext{event: "shutdown", bytes: 90, durationMilliseconds: 12})

	want := "pipewisp: type=event event=resume bytes=12 elapsed_ms=34\n" +
		"pipewisp: type=event event=shutdown reason=eof bytes=56 elapsed_ms=78\n" +
		"pipewisp: type=event event=shutdown bytes=90 elapsed_ms=12\n"
	if got := diagnostics.String(); got != want {
		t.Fatalf("diagnostics = %q, want %q", got, want)
	}
}

func TestParseVerbose(t *testing.T) {
	got, help, err := parseArgs([]string{"--verbose"})
	if err != nil || help || !got.verbose {
		t.Fatalf("parseArgs(--verbose) = %#v, help=%v, err=%v", got, help, err)
	}
	if _, _, err := parseArgs([]string{"--verbose", "--verbose"}); err == nil || !strings.Contains(err.Error(), "--verbose specified more than once") {
		t.Fatalf("duplicate --verbose error = %v", err)
	}
	for _, args := range [][]string{{"--verbose=true"}, {"--verbose="}, {"--verbose", "false"}, {"-v"}} {
		if _, _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) succeeded, want error", args)
		}
	}
	for _, args := range [][]string{{"--version", "--verbose"}, {"--verbose", "--version"}} {
		if _, _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) succeeded, want combination error", args)
		}
	}
	for _, args := range [][]string{{"--help", "--verbose"}, {"--verbose", "--help"}} {
		if _, help, err := parseArgs(args); err != nil || !help {
			t.Errorf("parseArgs(%v) = help=%v, err=%v, want help", args, help, err)
		}
	}
}

func TestVerboseWithoutHooksReportsLifecycleAndPreservesStdout(t *testing.T) {
	var output, diagnostics bytes.Buffer
	if got := Run([]string{"--verbose"}, strings.NewReader("input"), &output, &diagnostics); got != 0 {
		t.Fatalf("Run() status = %d; diagnostics=%q", got, diagnostics.String())
	}
	if output.String() != "input" {
		t.Fatalf("stdout = %q, want input", output.String())
	}
	got := diagnostics.String()
	for _, want := range []string{
		"pipewisp: type=event event=ready bytes=0 elapsed_ms=0",
		"pipewisp: type=event event=first-data bytes=0 elapsed_ms=",
		"pipewisp: type=event event=shutdown reason=eof bytes=5 elapsed_ms=",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("diagnostics=%q, missing %q", got, want)
		}
	}
}

func TestVerboseFirstDataReadBoundaries(t *testing.T) {
	wantErr := errors.New("read failed")
	tests := []struct {
		name          string
		input         io.Reader
		wantStatus    int
		wantOutput    string
		wantFirstData int
		wantReason    string
	}{
		{name: "empty EOF", input: strings.NewReader(""), wantStatus: 0, wantFirstData: 0, wantReason: "eof"},
		{name: "zero then data plus EOF", input: &scriptedReader{results: []scriptedRead{{}, {data: []byte("data"), err: io.EOF}}}, wantStatus: 0, wantOutput: "data", wantFirstData: 1, wantReason: "eof"},
		{name: "data plus EOF", input: &dataAndErrorReader{data: []byte("data"), err: io.EOF}, wantStatus: 0, wantOutput: "data", wantFirstData: 1, wantReason: "eof"},
		{name: "data plus error", input: &dataAndErrorReader{data: []byte("data"), err: wantErr}, wantStatus: 1, wantOutput: "data", wantFirstData: 1, wantReason: "io-error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output, diagnostics bytes.Buffer
			status := runWithOptions(options{verbose: true}, tt.input, &output, &diagnostics)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; diagnostics=%q", status, tt.wantStatus, diagnostics.String())
			}
			if got := output.String(); got != tt.wantOutput {
				t.Fatalf("stdout = %q, want %q", got, tt.wantOutput)
			}
			if got := strings.Count(diagnostics.String(), "type=event event=first-data "); got != tt.wantFirstData {
				t.Fatalf("first-data records = %d, want %d; diagnostics=%q", got, tt.wantFirstData, diagnostics.String())
			}
			if !strings.Contains(diagnostics.String(), "type=event event=shutdown reason="+tt.wantReason+" ") {
				t.Fatalf("diagnostics=%q, missing shutdown reason %q", diagnostics.String(), tt.wantReason)
			}
		})
	}
}

func TestVerboseFirstDataPrecedesFirstOutputWrite(t *testing.T) {
	events := make(chan string, 8)
	output := &eventChannelWriter{label: "output", events: events}
	diagnostics := &eventChannelWriter{label: "diagnostics", events: events}

	if status := runWithOptions(options{verbose: true}, strings.NewReader("data"), output, diagnostics); status != 0 {
		t.Fatalf("status = %d, want 0", status)
	}
	var observed []string
	for len(events) > 0 {
		observed = append(observed, <-events)
	}
	firstData := eventIndex(observed, "type=event event=first-data")
	firstWrite := eventIndex(observed, "output:data")
	if firstData < 0 || firstWrite < 0 || firstData > firstWrite {
		t.Fatalf("event order = %#v, want first-data before first output", observed)
	}
}

func TestVerboseDiagnosticWriteFailuresDoNotChangeStreamOutcome(t *testing.T) {
	tests := []struct {
		name        string
		diagnostics io.Writer
	}{
		{name: "error", diagnostics: errorWriter{err: errors.New("diagnostics unavailable")}},
		{name: "short write", diagnostics: &partialWriter{max: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			if status := runWithOptions(options{verbose: true}, strings.NewReader("input"), &output, tt.diagnostics); status != 0 {
				t.Fatalf("status = %d, want 0", status)
			}
			if got := output.String(); got != "input" {
				t.Fatalf("stdout = %q, want input", got)
			}
		})
	}
}

func TestVerboseDiagnosticWriteIsSynchronous(t *testing.T) {
	diagnostics := &blockingWriter{entered: make(chan struct{}), release: make(chan struct{})}
	var output bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runWithOptions(options{verbose: true}, strings.NewReader("input"), &output, diagnostics)
	}()

	select {
	case <-diagnostics.entered:
	case <-time.After(time.Second):
		t.Fatal("ready diagnostic did not reach writer")
	}
	if output.Len() != 0 {
		t.Fatalf("stdout advanced while ready diagnostic was blocked: %q", output.String())
	}
	close(diagnostics.release)
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("status = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithOptions did not finish after diagnostics release")
	}
	if got := output.String(); got != "input" {
		t.Fatalf("stdout = %q, want input", got)
	}
}

func TestVerboseObservationAndDisabledFastPath(t *testing.T) {
	t.Run("verbose observation bypasses source WriterTo", func(t *testing.T) {
		input := &writerToReader{data: []byte("input")}
		var output, diagnostics bytes.Buffer
		if status := runWithOptions(options{verbose: true}, input, &output, &diagnostics); status != 0 {
			t.Fatalf("status = %d, want 0", status)
		}
		if input.writeToCalled {
			t.Fatal("verbose first-data observation unexpectedly used source WriterTo")
		}
		if got := output.String(); got != "input" {
			t.Fatalf("stdout = %q, want input", got)
		}
	})

	t.Run("disabled retains source WriterTo", func(t *testing.T) {
		input := &writerToReader{data: []byte("input")}
		var output, diagnostics bytes.Buffer
		if status := runWithOptions(options{}, input, &output, &diagnostics); status != 0 {
			t.Fatalf("status = %d, want 0", status)
		}
		if !input.writeToCalled {
			t.Fatal("verbose-disabled copy did not retain source WriterTo")
		}
	})
}

func TestVerboseStrictReadyFailureHasNoShutdownEvent(t *testing.T) {
	var output, diagnostics bytes.Buffer
	opts := options{verbose: true, onReady: failingHookCommand("ready-failed"), onReadySet: true}
	if status := runWithOptions(opts, strings.NewReader("input"), &output, &diagnostics); status != 1 {
		t.Fatalf("status = %d, want 1", status)
	}
	if strings.Contains(diagnostics.String(), "type=event event=shutdown") {
		t.Fatalf("strict ready failure emitted shutdown: %q", diagnostics.String())
	}
}

func TestVerboseFirstDataFailureUsesReasonlessShutdown(t *testing.T) {
	var output, diagnostics bytes.Buffer
	opts := options{verbose: true, onFirstData: failingHookCommand("first-data-failed"), onFirstDataSet: true}
	if status := runWithOptions(opts, strings.NewReader("input"), &output, &diagnostics); status != 1 {
		t.Fatalf("status = %d, want 1", status)
	}
	if got := output.String(); got != "input" {
		t.Fatalf("stdout = %q, want input", got)
	}
	for _, line := range strings.Split(diagnostics.String(), "\n") {
		if strings.Contains(line, "type=event event=shutdown") && strings.Contains(line, " reason=") {
			t.Fatalf("reason-less shutdown included reason: %q", line)
		}
	}
}
