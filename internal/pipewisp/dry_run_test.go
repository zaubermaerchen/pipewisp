package pipewisp

// This file verifies dry-run option parsing and hook suppression.

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseArgsDryRun(t *testing.T) {
	got, help, err := parseArgs([]string{"--dry-run"})
	if err != nil {
		t.Fatalf("parseArgs() error = %v", err)
	}
	if help {
		t.Fatal("parseArgs() help = true, want false")
	}
	if !got.dryRun {
		t.Fatalf("parseArgs() dryRun = false, want true: %#v", got)
	}

	if _, _, err := parseArgs([]string{"--dry-run", "--dry-run"}); err == nil || !strings.Contains(err.Error(), "--dry-run specified more than once") {
		t.Fatalf("duplicate --dry-run error = %v, want duplicate option error", err)
	}
}

func TestDryRunPreservesInputAndSuppressesHooks(t *testing.T) {
	directory := t.TempDir()
	markers := []string{
		"ready.marker",
		"first-data.marker",
		"shutdown.marker",
	}
	commands := make([]string, len(markers))
	for i, marker := range markers {
		commands[i] = hookStartMarkerCommand(directory + string(os.PathSeparator) + marker)
	}

	input := []byte{0x00, 0x01, 0x7f, 0x80, 0xfe, 0xff, '\n'}
	var output, diagnostics bytes.Buffer
	status := Run([]string{
		"--dry-run",
		"--on-ready", commands[0],
		"--on-first-data", commands[1],
		"--on-shutdown", commands[2],
	}, bytes.NewReader(input), &output, &diagnostics)
	if status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}
	if !bytes.Equal(output.Bytes(), input) {
		t.Fatalf("stdout = %x, want %x", output.Bytes(), input)
	}
	for _, marker := range markers {
		if _, err := os.Stat(directory + string(os.PathSeparator) + marker); err == nil {
			t.Fatalf("dry-run hook created %s", marker)
		} else if !os.IsNotExist(err) {
			t.Fatalf("stat %s: %v", marker, err)
		}
	}
	want := "pipewisp: [DRY RUN] on-ready: " + strconv.Quote(commands[0]) + "\n" +
		"pipewisp: [DRY RUN] on-first-data: " + strconv.Quote(commands[1]) + "\n" +
		"pipewisp: [DRY RUN] on-shutdown: " + strconv.Quote(commands[2]) + "\n"
	if got := diagnostics.String(); got != want {
		t.Fatalf("diagnostics = %q, want %q", got, want)
	}
}

func TestDryRunWithNameUsesNamedDiagnosticPrefix(t *testing.T) {
	var output, diagnostics bytes.Buffer
	if status := Run([]string{"--dry-run", "--name", "relay", "--on-ready", "true"}, strings.NewReader(""), &output, &diagnostics); status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}
	if got, want := diagnostics.String(), "pipewisp[relay]: [DRY RUN] on-ready: \"true\"\n"; got != want {
		t.Fatalf("diagnostics = %q, want %q", got, want)
	}
}

func TestDryRunEscapesMultilineDiagnosticCommand(t *testing.T) {
	command := "printf 'line1\nline2\r\x1b'"
	var output, diagnostics bytes.Buffer
	if status := Run([]string{"--dry-run", "--on-ready", command}, strings.NewReader(""), &output, &diagnostics); status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}
	if got, want := strings.Count(diagnostics.String(), "\n"), 1; got != want {
		t.Fatalf("diagnostic line count = %d, want %d: %q", got, want, diagnostics.String())
	}
	if !strings.Contains(diagnostics.String(), strconv.Quote(command)) {
		t.Fatalf("diagnostics = %q, want quoted command %q", diagnostics.String(), strconv.Quote(command))
	}
}

func TestDryRunSuppressesAsyncHooksAndPreservesIdleLifecycle(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	defer readEvents.Close()

	records := make(chan map[string]json.RawMessage, 16)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		decoder := json.NewDecoder(readEvents)
		for {
			var record map[string]json.RawMessage
			if err := decoder.Decode(&record); err != nil {
				return
			}
			records <- record
		}
	}()

	marker := t.TempDir() + string(os.PathSeparator) + "async.marker"
	command := hookStartMarkerCommand(marker)
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	var output, diagnostics bytes.Buffer
	status := make(chan int, 1)
	go func() {
		status <- Run([]string{
			"--dry-run",
			"--events-fd", strconv.FormatUint(uint64(testEventFD(t, writeEvents)), 10),
			"--idle", "5ms",
			"--on-idle.async", command,
		}, input, &output, &diagnostics)
	}()

	for _, want := range []string{"ready", "first-data", "idle", "side-effect"} {
		select {
		case record := <-records:
			if got := rawJSONText(t, record, "event"); got != want {
				t.Fatalf("event = %q, want %q", got, want)
			}
			if want == "side-effect" {
				if got := rawJSONText(t, record, "trigger"); got != "idle" {
					t.Errorf("async side effect trigger = %q, want idle", got)
				}
				if got := rawJSONText(t, record, "reason"); got != "dry-run" {
					t.Errorf("async dry-run reason = %q, want dry-run", got)
				}
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for %s event", want)
		}
	}

	close(input.secondReady)
	for _, want := range []string{"resume", "shutdown"} {
		select {
		case record := <-records:
			if got := rawJSONText(t, record, "event"); got != want {
				t.Fatalf("event = %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for %s event", want)
		}
	}
	select {
	case got := <-status:
		if got != 0 {
			t.Fatalf("Run() status = %d, want 0; diagnostics = %q", got, diagnostics.String())
		}
	case <-time.After(time.Second):
		t.Fatal("Run() did not finish")
	}
	if got, want := output.String(), "ab"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("dry-run async hook created marker")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat async marker: %v", err)
	}
	if !strings.Contains(diagnostics.String(), "[DRY RUN] on-idle: "+strconv.Quote(command)) {
		t.Fatalf("diagnostics = %q, want dry-run async report", diagnostics.String())
	}
	_ = writeEvents.Close()
	<-readDone
}

func TestDryRunSuppressesSyncIdleAndResumeHooks(t *testing.T) {
	directory := t.TempDir()
	idleMarker := directory + string(os.PathSeparator) + "idle.marker"
	resumeMarker := directory + string(os.PathSeparator) + "resume.marker"
	input := &gatedReader{first: []byte("a"), second: []byte("b"), secondReady: make(chan struct{})}
	var output bytes.Buffer
	diagnosticEvents := make(chan string, 16)
	diagnostics := &eventChannelWriter{label: "diagnostics", events: diagnosticEvents}
	done := make(chan int, 1)
	go func() {
		done <- Run([]string{
			"--dry-run",
			"--idle", "5ms",
			"--on-idle", hookStartMarkerCommand(idleMarker),
			"--on-resume", hookStartMarkerCommand(resumeMarker),
			"--on-shutdown", "true",
		}, input, &output, diagnostics)
	}()
	idleReportSeen := false
	var diagnosticText strings.Builder
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for !idleReportSeen {
		select {
		case diagnostic := <-diagnosticEvents:
			diagnosticText.WriteString(diagnostic)
			idleReportSeen = strings.Contains(diagnostic, "[DRY RUN] on-idle")
		case <-deadline.C:
			t.Fatal("sync idle dry-run report was not emitted")
		}
	}
	input.releaseSecond()
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("Run() status = %d, want 0", status)
		}
	case <-time.After(time.Second):
		t.Fatal("Run() did not finish after release")
	}
	if got, want := output.String(), "ab"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	for _, marker := range []string{idleMarker, resumeMarker} {
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("dry-run hook created %s", marker)
		} else if !os.IsNotExist(err) {
			t.Fatalf("stat %s: %v", marker, err)
		}
	}
	for {
		select {
		case diagnostic := <-diagnosticEvents:
			diagnosticText.WriteString(diagnostic)
		default:
			if !strings.Contains(diagnosticText.String(), "[DRY RUN] on-idle: "+strconv.Quote(hookStartMarkerCommand(idleMarker))) {
				t.Fatalf("diagnostics = %q, missing idle dry-run report", diagnosticText.String())
			}
			if !strings.Contains(diagnosticText.String(), "[DRY RUN] on-resume: "+strconv.Quote(hookStartMarkerCommand(resumeMarker))) {
				t.Fatalf("diagnostics = %q, missing resume dry-run report", diagnosticText.String())
			}
			return
		}
	}
}

func TestDryRunContinuesAfterEventWriteFailure(t *testing.T) {
	readEvents, writeEvents := newObservationPipe(t)
	_ = readEvents.Close()
	defer writeEvents.Close()

	var output bytes.Buffer
	diagnostics := newNotifyingDiagnosticWriter()
	status := Run([]string{
		"--dry-run",
		"--events-fd", strconv.FormatUint(uint64(testEventFD(t, writeEvents)), 10),
		"--on-ready", "true",
		"--on-shutdown", "true",
	}, strings.NewReader("input"), &output, diagnostics)
	if status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}
	if got, want := output.String(), "input"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	diagnostics.waitWarning(t)
	if got := strings.Count(diagnostics.String(), "events disabled:"); got != 1 {
		t.Fatalf("diagnostics = %q, want one events warning", diagnostics.String())
	}
	if got := strings.Count(diagnostics.String(), "[DRY RUN]"); got != 2 {
		t.Fatalf("diagnostics = %q, want both dry-run reports", diagnostics.String())
	}
}
