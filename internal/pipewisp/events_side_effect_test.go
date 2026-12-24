package pipewisp

// This file verifies side-effect event records and their interaction with hook execution.

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunEventsFDEmitsSideEffectRecords(t *testing.T) {
	eventsFile, eventsWrite, finishEvents := newEventCapture(t)

	command := hookOutputCommand("ready")
	var output, diagnostics bytes.Buffer
	status := Run([]string{
		"--events-fd", strconv.FormatUint(uint64(testEventFD(t, eventsWrite)), 10),
		"--on-ready", command,
		"--on-shutdown", "true",
	}, strings.NewReader(""), &output, &diagnostics)
	if status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}

	finishEvents()
	records := decodeDryRunEventRecords(t, eventsFile)
	if got, want := len(records), 4; got != want {
		t.Fatalf("event count = %d, want %d: %#v", got, want, records)
	}
	wantEvents := []string{"ready", "side-effect", "shutdown", "side-effect"}
	for i, record := range records[:4] {
		if got := rawJSONText(t, record, "event"); got != wantEvents[i] {
			t.Errorf("event %d = %q, want %q", i, got, wantEvents[i])
		}
	}
	if got := rawJSONText(t, records[1], "type"); got != "execute-command" {
		t.Errorf("ready side effect type = %q, want execute-command", got)
	}
	if got := rawJSONText(t, records[1], "trigger"); got != "ready" {
		t.Errorf("ready side effect trigger = %q, want ready", got)
	}
	if got := rawJSONText(t, records[1], "command"); got != command {
		t.Errorf("ready side effect command = %q, want %q", got, command)
	}
	if got := rawJSONBool(t, records[1], "executed"); !got {
		t.Error("ready side effect executed = false, want true")
	}
	if _, ok := records[1]["reason"]; ok {
		t.Errorf("successful side effect has reason: %#v", records[1])
	}
}

func TestRunEventsFDDryRunSideEffectRecords(t *testing.T) {
	eventsFile, eventsWrite, finishEvents := newEventCapture(t)

	command := `printf 'not-run'`
	var output, diagnostics bytes.Buffer
	status := Run([]string{
		"--dry-run",
		"--events-fd", strconv.FormatUint(uint64(testEventFD(t, eventsWrite)), 10),
		"--on-ready", command,
		"--on-first-data", "true",
		"--on-shutdown", "true",
	}, strings.NewReader("input"), &output, &diagnostics)
	if status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics = %q", status, diagnostics.String())
	}
	if got, want := output.String(), "input"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	wantDiagnostics := "pipewisp: [DRY RUN] on-ready: " + strconv.Quote(command) + "\n" +
		"pipewisp: [DRY RUN] on-first-data: \"true\"\n" +
		"pipewisp: [DRY RUN] on-shutdown: \"true\"\n"
	if got := diagnostics.String(); got != wantDiagnostics {
		t.Fatalf("diagnostics = %q, want %q", got, wantDiagnostics)
	}

	finishEvents()
	records := decodeDryRunEventRecords(t, eventsFile)
	if got, want := len(records), 6; got != want {
		t.Fatalf("event count = %d, want %d: %#v", got, want, records)
	}
	wantEvents := []string{"ready", "side-effect", "first-data", "side-effect", "shutdown", "side-effect"}
	for i, want := range wantEvents {
		if got := rawJSONText(t, records[i], "event"); got != want {
			t.Errorf("event %d = %q, want %q", i, got, want)
		}
		if want != "side-effect" {
			continue
		}
		if got := rawJSONBool(t, records[i], "executed"); got {
			t.Errorf("dry-run side effect %d executed = true, want false", i)
		}
		if got := rawJSONText(t, records[i], "reason"); got != "dry-run" {
			t.Errorf("dry-run side effect %d reason = %q, want dry-run", i, got)
		}
	}
}

func TestAsyncHookEmitsNormalSideEffectRecord(t *testing.T) {
	eventsFile, eventsWrite, finishEvents := newEventCapture(t)

	var diagnostics bytes.Buffer
	emitter := newEventEmitter(int(testEventFD(t, eventsWrite)), &diagnostics)
	if emitter == nil {
		t.Fatal("newEventEmitter() returned nil")
	}
	manager := newAsyncHookManager(io.Discard)
	manager.events = emitter
	manager.start("on-idle", "true", hookContext{event: "idle"}, 0)
	manager.stopAndWait()
	emitter.close()

	finishEvents()
	records := decodeDryRunEventRecords(t, eventsFile)
	if got, want := len(records), 1; got != want {
		t.Fatalf("event count = %d, want %d: %#v", got, want, records)
	}
	if got := rawJSONText(t, records[0], "event"); got != "side-effect" {
		t.Fatalf("event = %q, want side-effect", got)
	}
	if got := rawJSONText(t, records[0], "trigger"); got != "idle" {
		t.Fatalf("trigger = %q, want idle", got)
	}
	if got := rawJSONText(t, records[0], "command"); got != "true" {
		t.Fatalf("command = %q, want true", got)
	}
	if !rawJSONBool(t, records[0], "executed") {
		t.Fatal("executed = false, want true")
	}
	if _, ok := records[0]["reason"]; ok {
		t.Fatalf("successful side-effect has reason: %#v", records[0])
	}
}

func TestSideEffectRemainsExecutedForHookOutcomes(t *testing.T) {
	tests := []struct {
		name       string
		command    string
		args       []string
		wantStatus int
	}{
		{name: "nonzero", command: failingHookCommand("nonzero"), wantStatus: 1},
		{name: "timeout", command: hookSleepCommand(time.Second), args: []string{"--hook-timeout", "20ms"}, wantStatus: 1},
		{name: "ignored nonzero", command: failingHookCommand("ignored"), args: []string{"--ignore-hook-errors"}, wantStatus: 0},
	}
	if runtime.GOOS != "windows" {
		tests = append(tests, struct {
			name       string
			command    string
			args       []string
			wantStatus int
		}{name: "signal", command: "kill -TERM $$", wantStatus: 1})
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			eventsFile, eventsWrite, finishEvents := newEventCapture(t)

			args := []string{"--events-fd", strconv.FormatUint(uint64(testEventFD(t, eventsWrite)), 10), "--on-ready", test.command}
			args = append(args, test.args...)
			var output, diagnostics bytes.Buffer
			if status := Run(args, strings.NewReader(""), &output, &diagnostics); status != test.wantStatus {
				t.Fatalf("Run() status = %d, want %d; diagnostics = %q", status, test.wantStatus, diagnostics.String())
			}
			finishEvents()
			records := decodeDryRunEventRecords(t, eventsFile)
			var sideEffect map[string]json.RawMessage
			for _, record := range records {
				if rawJSONText(t, record, "event") == "side-effect" {
					sideEffect = record
					break
				}
			}
			if sideEffect == nil {
				t.Fatalf("records = %#v, missing side-effect record", records)
			}
			if !rawJSONBool(t, sideEffect, "executed") {
				t.Fatalf("side-effect = %#v, executed = false, want true", sideEffect)
			}
			if _, ok := sideEffect["reason"]; ok {
				t.Fatalf("start-successful side-effect has reason: %#v", sideEffect)
			}
		})
	}
}

func TestHookTimeoutStopsProcessWhileSideEffectCallbackBlocks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the short POSIX sleep makes the process-stop observation deterministic")
	}
	const timeout = 50 * time.Millisecond
	const processDuration = time.Second

	directory := t.TempDir()
	startedPath := directory + string(os.PathSeparator) + "started"
	completedPath := directory + string(os.PathSeparator) + "completed"
	command := hookStartMarkerCommand(startedPath) + hookSleepCommand(processDuration) + hookMarkerCommand(completedPath)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	callbackEntered := make(chan struct{})
	done, expire := startHookWithControlledTimeout(t, command, io.Discard, timeout, func(executed bool, reason string) {
		if !executed || reason != "" {
			return
		}
		close(callbackEntered)
		<-release
	})

	select {
	case <-callbackEntered:
	case <-time.After(time.Second):
		t.Fatal("side-effect callback was not reached after process start")
	}
	waitForHookFile(t, startedPath)
	expire()
	// Keep the callback blocked past natural completion so a missing timeout
	// cannot pass merely because the process has not reached its marker yet.
	time.Sleep(processDuration + 100*time.Millisecond)
	if _, err := os.Stat(completedPath); err == nil {
		t.Fatal("hook process completed while side-effect callback was blocked")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat completed marker: %v", err)
	}

	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("hook result = %v, want timeout", err)
		}
	case <-time.After(time.Second):
		t.Fatal("hook did not finish after side-effect callback was released")
	}
}

func TestHookDirectlyForwardsLargeOutputWithEventsFD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dd is not available on Windows")
	}
	const chunkSize = 128 * 1024
	command := "dd if=/dev/zero bs=" + strconv.Itoa(chunkSize) + " count=1 2>/dev/null; dd if=/dev/zero bs=" + strconv.Itoa(chunkSize) + " count=1 1>&2 2>/dev/null"
	_, eventsWrite, finishEvents := newEventCapture(t)
	defer finishEvents()

	var output, diagnostics bytes.Buffer
	if status := Run([]string{"--events-fd", strconv.FormatUint(uint64(testEventFD(t, eventsWrite)), 10), "--on-ready", command}, strings.NewReader(""), &output, &diagnostics); status != 0 {
		t.Fatalf("Run() status = %d, want 0; diagnostics length = %d", status, diagnostics.Len())
	}
	if got, want := diagnostics.Len(), 2*chunkSize; got != want {
		t.Fatalf("diagnostics length = %d, want %d", got, want)
	}
}

func decodeDryRunEventRecords(t *testing.T, file *os.File) []map[string]json.RawMessage {
	t.Helper()
	if _, err := file.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(file)
	var records []map[string]json.RawMessage
	for {
		var record map[string]json.RawMessage
		err := decoder.Decode(&record)
		if err == io.EOF {
			return records
		}
		if err != nil {
			t.Fatalf("decode event record: %v", err)
		}
		records = append(records, record)
	}
}

func rawJSONText(t *testing.T, record map[string]json.RawMessage, key string) string {
	t.Helper()
	var value string
	if err := json.Unmarshal(record[key], &value); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}
	return value
}

func rawJSONBool(t *testing.T, record map[string]json.RawMessage, key string) bool {
	t.Helper()
	var value bool
	if err := json.Unmarshal(record[key], &value); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}
	return value
}
