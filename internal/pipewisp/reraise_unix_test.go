//go:build !windows

package pipewisp

// This file verifies, in subprocesses of the real binary, that termination
// signals end the process by the same signal, that signals ignored at startup
// stay ignored, and that blocked stderr writes do not hold up cleanup
// (SPEC §8.2, §8.4; shared spec C4.1, C4.3).

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// cleanupWithin bounds how long a regression test waits for cleanup that a
// blocked write must not delay. Normal cleanup takes milliseconds; the bound
// only decides failure.
const cleanupWithin = 15 * time.Second

func waitForMarkerWithin(t *testing.T, cmd *exec.Cmd, path string, within time.Duration) {
	t.Helper()
	deadline := time.NewTimer(within)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			_ = cmd.Process.Kill()
			t.Fatalf("marker %q was not created within %s", path, within)
		}
	}
}

// stallPipe fills the pipe behind w until a write would block, then restores
// blocking mode, so the next write by the child blocks until a reader drains.
// The description is shared with the child, so the mode must be restored
// before the child writes again.
func stallPipe(t *testing.T, w *os.File) {
	t.Helper()
	fd := int(w.Fd()) // Fd puts the descriptor in blocking mode.
	if err := syscall.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte("x"), 4096)
	for {
		if _, err := syscall.Write(fd, chunk); err != nil {
			if err == syscall.EAGAIN {
				break
			}
			t.Fatalf("filling stderr pipe: %v", err)
		}
	}
	if err := syscall.SetNonblock(fd, false); err != nil {
		t.Fatal(err)
	}
}

// newNonblockingEventsPipe returns a pipe whose descriptors were made
// nonblocking by the test, as --events-fd requires. os.NewFile keeps such a
// descriptor nonblocking when it is handed to a child through ExtraFiles.
func newNonblockingEventsPipe(t *testing.T) (read, write *os.File) {
	t.Helper()
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		unix.CloseOnExec(fd)
		if err := unix.SetNonblock(fd, true); err != nil {
			t.Fatal(err)
		}
	}
	return os.NewFile(uintptr(fds[0]), "events-read"), os.NewFile(uintptr(fds[1]), "events-write")
}

func TestSubprocessIgnoredTerminationSignalsStayIgnored(t *testing.T) {
	for _, tt := range []struct {
		name   string
		signal syscall.Signal
		trap   string
	}{
		{name: "hangup", signal: syscall.SIGHUP, trap: "HUP"},
		{name: "interrupt", signal: syscall.SIGINT, trap: "INT"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			binary := buildPipewispBinary(t)
			directory := t.TempDir()
			ready := filepath.Join(directory, "ready.marker")
			shutdowns := filepath.Join(directory, "shutdowns")
			// The shell ignores the signal and execs pipewisp, which inherits
			// the SIG_IGN disposition.
			script := `trap '' ` + tt.trap + `; exec "$0" "$@"`
			cmd := exec.Command("/bin/sh", "-c", script, binary,
				"--verbose",
				"--on-ready", "printf ready > "+unixQuote(ready),
				"--on-shutdown", "printf x >> "+unixQuote(shutdowns))
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waitForMarkerWithin(t, cmd, ready, cleanupWithin)

			// Signals to one process are delivered in order, so if the ignored
			// signal had started cleanup, it would decide the final status.
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			requireSignaledBy(t, cmd, syscall.SIGTERM, &stderr)
			if got := readMarker(t, shutdowns); got != "x" {
				t.Fatalf("shutdown hook runs = %q, want exactly one", got)
			}
			if strings.Contains(stderr.String(), "SIG"+tt.trap) {
				t.Fatalf("stderr = %q, ignored signal must not be observed", stderr.String())
			}
		})
	}
}

// TestSubprocessStalledStderrDoesNotDelayTermination is the Q-11 regression:
// with --verbose and a stderr that nobody reads, cleanup still runs and the
// parent still observes the termination signal.
func TestSubprocessStalledStderrDoesNotDelayTermination(t *testing.T) {
	for _, tt := range []struct {
		name     string
		shutdown func(marker string) string
	}{
		{name: "verbose records", shutdown: func(marker string) string {
			return "printf x > " + unixQuote(marker)
		}},
		{name: "forwarded hook output", shutdown: func(marker string) string {
			// More output than a pipe holds, so forwarding it blocks on stderr.
			return "head -c 300000 /dev/zero; printf x > " + unixQuote(marker)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			binary := buildPipewispBinary(t)
			directory := t.TempDir()
			ready := filepath.Join(directory, "ready.marker")
			shutdown := filepath.Join(directory, "shutdown.marker")
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			cmd := exec.Command(binary, "--verbose",
				"--on-ready", "printf ready > "+unixQuote(ready),
				"--on-shutdown", tt.shutdown(shutdown))
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			cmd.Stderr = writer
			cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waitForMarkerWithin(t, cmd, ready, cleanupWithin)
			stallPipe(t, writer)

			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			// The reader is never drained: cleanup must not wait for stderr.
			waitForMarkerWithin(t, cmd, shutdown, cleanupWithin)
			requireSignaledBy(t, cmd, syscall.SIGTERM, nil)
		})
	}
}

// TestSubprocessSignalDuringEOFShutdownKeepsReason is the Q-12 regression: a
// signal arriving while --on-shutdown runs after EOF decides the final status,
// but the reason stays eof and cleanup is not restarted.
func TestSubprocessSignalDuringEOFShutdownKeepsReason(t *testing.T) {
	binary := buildPipewispBinary(t)
	directory := t.TempDir()
	gate := filepath.Join(directory, "gate.fifo")
	if err := unix.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	reasons := filepath.Join(directory, "reasons")
	// The reasons file is complete before the ready marker is renamed into
	// place, so seeing the marker never races a partial write. The FIFO has no
	// writer, so the hook stays blocked until pipewisp stops it.
	ready := filepath.Join(directory, "ready")
	pending := filepath.Join(directory, "ready.tmp")
	shutdown := "printf '%s;' \"$PIPEWISP_REASON\" >> " + unixQuote(reasons) +
		"; : > " + unixQuote(pending) + "; mv " + unixQuote(pending) + " " + unixQuote(ready) +
		"; read _ < " + unixQuote(gate)

	eventsRead, eventsWrite := newNonblockingEventsPipe(t)
	defer eventsRead.Close()
	cmd := exec.Command(binary, "--verbose", "--events-fd", "3", "--on-shutdown", shutdown)
	cmd.Stdin = strings.NewReader("")
	cmd.ExtraFiles = []*os.File{eventsWrite}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = eventsWrite.Close()
	events := make(chan []byte, 1)
	go func() {
		data, _ := io.ReadAll(eventsRead)
		events <- data
	}()

	waitForMarkerWithin(t, cmd, ready, cleanupWithin)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	requireSignaledBy(t, cmd, syscall.SIGTERM, &stderr)

	if got := readMarker(t, reasons); got != "eof;" {
		t.Fatalf("shutdown hook reasons = %q, want one run with reason eof", got)
	}
	log := stderr.String()
	if got := strings.Count(log, "type=event event=shutdown"); got != 1 {
		t.Fatalf("verbose shutdown records = %d, want 1; stderr = %q", got, log)
	}
	if !strings.Contains(log, "event=shutdown reason=eof") || strings.Contains(log, "reason=signal") {
		t.Fatalf("stderr = %q, want shutdown reason eof to be kept", log)
	}
	if got := strings.Count(string(<-events), `"event":"shutdown"`); got != 1 {
		t.Fatalf("shutdown events = %d, want 1", got)
	}
}

func TestTerminationSignalsSkipIgnoredInterruptAndHangup(t *testing.T) {
	for _, tt := range []struct {
		name    string
		ignored map[os.Signal]bool
		want    []os.Signal
	}{
		{name: "none ignored", want: []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP}},
		{name: "hangup ignored", ignored: map[os.Signal]bool{syscall.SIGHUP: true}, want: []os.Signal{syscall.SIGTERM, syscall.SIGINT}},
		{name: "interrupt ignored", ignored: map[os.Signal]bool{syscall.SIGINT: true}, want: []os.Signal{syscall.SIGTERM, syscall.SIGHUP}},
		{name: "both ignored", ignored: map[os.Signal]bool{syscall.SIGINT: true, syscall.SIGHUP: true}, want: []os.Signal{syscall.SIGTERM}},
		{name: "terminate is always subscribed", ignored: map[os.Signal]bool{syscall.SIGTERM: true}, want: []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := terminationSignals(func(sig os.Signal) bool { return tt.ignored[sig] })
			if len(got) != len(tt.want) {
				t.Fatalf("terminationSignals() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("terminationSignals() = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// setReraiseInjection replaces the process-wide calls so a test observes the
// re-raise without signalling the test binary.
func setReraiseInjection(t *testing.T) (kills *[]syscall.Signal, exits *[]int) {
	t.Helper()
	kills, exits = new([]syscall.Signal), new([]int)
	oldKill, oldExit := killSelf, exitProcess
	killSelf = func(sig syscall.Signal) error {
		*kills = append(*kills, sig)
		return nil
	}
	exitProcess = func(status int) { *exits = append(*exits, status) }
	t.Cleanup(func() { killSelf, exitProcess = oldKill, oldExit })
	return kills, exits
}

// SIGUSR1 stands in for a termination signal so that resetting its
// disposition cannot affect the test binary's own signal handling.
func TestFinishProcessRaisesSignalThenFallsBackToExitStatus(t *testing.T) {
	kills, exits := setReraiseInjection(t)
	finishProcess(143, syscall.SIGUSR1)
	if len(*kills) != 1 || (*kills)[0] != syscall.SIGUSR1 {
		t.Fatalf("raised signals = %v, want [SIGUSR1]", *kills)
	}
	// The stub does not end the process, which is the Q-18 case.
	if len(*exits) != 1 || (*exits)[0] != 143 {
		t.Fatalf("exit statuses = %v, want fallback [143]", *exits)
	}
}

func TestFinishProcessWithoutSignalExitsWithoutRaising(t *testing.T) {
	kills, exits := setReraiseInjection(t)
	finishProcess(1, nil)
	if len(*kills) != 0 {
		t.Fatalf("raised signals = %v, want none", *kills)
	}
	if len(*exits) != 1 || (*exits)[0] != 1 {
		t.Fatalf("exit statuses = %v, want [1]", *exits)
	}
}

// TestSubprocessTerminationDuringBlockedReadyRecordSkipsReadyHook is the
// regression for a termination that arrives while the first verbose record is
// blocked on stderr. The signal releases the write, and the process must
// observe it before starting --on-ready, so a hook that never exits cannot
// hold up cleanup. --on-shutdown still runs.
func TestSubprocessTerminationDuringBlockedReadyRecordSkipsReadyHook(t *testing.T) {
	directory := t.TempDir()
	readyMarker := filepath.Join(directory, "ready.marker")
	shutdownMarker := filepath.Join(directory, "shutdown.marker")
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stderrReader.Close()
	defer stderrWriter.Close()
	// Full before the start and never drained, so the first record blocks.
	stallPipe(t, stderrWriter)
	notifyReader, notifyWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer notifyReader.Close()
	defer notifyWriter.Close()

	cmd := exec.Command(os.Args[0], "--verbose",
		"--on-ready", "echo ready > "+unixQuote(readyMarker)+"; exec sleep 20",
		"--on-shutdown", "echo shutdown > "+unixQuote(shutdownMarker))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	cmd.Stderr = stderrWriter
	cmd.ExtraFiles = []*os.File{notifyWriter}
	cmd.Env = append(os.Environ(), testChildModeEnv+"="+testChildStalledReady, "GORACE=atexit_sleep_ms=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = notifyWriter.Close()

	// The pipe is full, so the write the child reports cannot complete.
	issued := make(chan struct{})
	go func() {
		_, _ = notifyReader.Read(make([]byte, 1))
		close(issued)
	}()
	select {
	case <-issued:
	case <-time.After(cleanupWithin):
		_ = cmd.Process.Kill()
		t.Fatal("the child did not issue its first stderr write")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait() // the status is read from ProcessState below
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(cleanupWithin):
		_ = cmd.Process.Kill()
		<-waited
		t.Fatal("one SIGTERM did not end the process: the ready hook ran and held up cleanup")
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Fatalf("process state = %v, want terminated by SIGTERM", cmd.ProcessState)
	}
	if _, err := os.Stat(readyMarker); err == nil {
		t.Fatal("--on-ready ran although termination had already arrived")
	}
	if got := readMarker(t, shutdownMarker); got != "shutdown\n" {
		t.Fatalf("shutdown marker = %q, want the shutdown hook to run", got)
	}
}

// TestSubprocessTerminationDuringReadyStartRecordCancelsReadyHook is the
// regression for a termination that arrives while the hook-start record is
// being written. The observation point for the hook must precede that write,
// so a signal accepted during it cancels the hook instead of being absorbed
// into the baseline of a hook that then runs uncancelled.
func TestSubprocessTerminationDuringReadyStartRecordCancelsReadyHook(t *testing.T) {
	directory := t.TempDir()
	readyMarker := filepath.Join(directory, "ready.marker")
	notifyReader, notifyWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer notifyReader.Close()
	defer notifyWriter.Close()

	cmd := exec.Command(os.Args[0], "--verbose",
		"--on-ready", "echo ready > "+unixQuote(readyMarker)+"; exec sleep 20")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.ExtraFiles = []*os.File{notifyWriter}
	cmd.Env = append(os.Environ(), testChildModeEnv+"="+testChildStalledHookStart, "GORACE=atexit_sleep_ms=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = notifyWriter.Close()

	issued := make(chan struct{})
	go func() {
		_, _ = notifyReader.Read(make([]byte, 1))
		close(issued)
	}()
	select {
	case <-issued:
	case <-time.After(cleanupWithin):
		_ = cmd.Process.Kill()
		t.Fatal("the child did not issue the hook-start record")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait() // the status is read from ProcessState below
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(cleanupWithin):
		_ = cmd.Process.Kill()
		<-waited
		t.Fatal("one SIGTERM did not end the process: the ready hook ran uncancelled")
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Fatalf("process state = %v, want terminated by SIGTERM", cmd.ProcessState)
	}
	// The start record must be paired with an interrupted record; a hook that
	// is skipped instead would leave neither.
	start := strings.Index(stderr.String(), "type=hook event=ready state=start")
	interrupted := strings.Index(stderr.String(), "type=hook event=ready state=interrupted signal=SIGTERM")
	if start < 0 || interrupted < start {
		t.Fatalf("stderr = %q, want ready state=start followed by state=interrupted", stderr.String())
	}
}

// TestSubprocessSecondTerminationStopsShutdownHookAfterCancelledReady covers
// the path where the signal cancelled --on-ready: --on-shutdown then runs with
// signal subscriptions still active, so a second signal stops that hook
// instead of leaving it behind.
func TestSubprocessSecondTerminationStopsShutdownHookAfterCancelledReady(t *testing.T) {
	binary := buildPipewispBinary(t)
	directory := t.TempDir()
	ready := filepath.Join(directory, "ready.marker")
	pidFile := filepath.Join(directory, "shutdown.pid")
	pidTemp := pidFile + ".tmp"
	cmd := exec.Command(binary,
		"--on-ready", "echo ready > "+unixQuote(ready)+"; exec sleep 30",
		"--on-shutdown", "echo $$ > "+unixQuote(pidTemp)+" && mv "+unixQuote(pidTemp)+" "+unixQuote(pidFile)+"; exec sleep 30")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForMarkerWithin(t, cmd, ready, cleanupWithin)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitForMarkerWithin(t, cmd, pidFile, cleanupWithin)
	hookPID, err := strconv.Atoi(strings.TrimSpace(readMarker(t, pidFile)))
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("shutdown hook pid: %v", err)
	}
	defer func() { _ = syscall.Kill(hookPID, syscall.SIGKILL) }()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	// A kill after the deadline turns a hang into a status failure below.
	killer := time.AfterFunc(cleanupWithin, func() { _ = cmd.Process.Kill() })
	defer killer.Stop()
	requireSignaledBy(t, cmd, syscall.SIGTERM, &stderr)
	// pipewisp reaped the hook before it exited, so the pid must be gone.
	if err := syscall.Kill(hookPID, 0); err != syscall.ESRCH {
		t.Fatalf("kill(%d, 0) = %v, want ESRCH: the shutdown hook outlived pipewisp", hookPID, err)
	}
}

// TestSubprocessSingleTerminationDoesNotInterruptShutdownHook is the
// regression for one signal being counted twice. The forwarder records the
// signal first and sends its forwarded copy later; the copy that reaches a
// running --on-shutdown must not be taken for a second signal. A later,
// distinct signal still stops the hook (Q-12).
func TestSubprocessSingleTerminationDoesNotInterruptShutdownHook(t *testing.T) {
	directory := t.TempDir()
	ready := filepath.Join(directory, "ready.marker")
	started := filepath.Join(directory, "started.marker")
	done := filepath.Join(directory, "done.marker")
	releaseReader, releaseWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer releaseReader.Close()
	defer releaseWriter.Close()

	cmd := exec.Command(os.Args[0], "--verbose",
		"--on-ready", "echo ready > "+unixQuote(ready)+"; exec sleep 30",
		"--on-shutdown", "echo started > "+unixQuote(started)+"; sleep 1; echo done > "+unixQuote(done))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.ExtraFiles = []*os.File{releaseReader}
	cmd.Env = append(os.Environ(), testChildModeEnv+"="+testChildDelayedForward, "GORACE=atexit_sleep_ms=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = releaseReader.Close()
	waitForMarkerWithin(t, cmd, ready, cleanupWithin)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// The forwarder has recorded the signal and is held before the send.
	// --on-shutdown starts from a baseline that already includes it.
	waitForMarkerWithin(t, cmd, started, cleanupWithin)
	_ = releaseWriter.Close()

	killer := time.AfterFunc(cleanupWithin, func() { _ = cmd.Process.Kill() })
	defer killer.Stop()
	requireSignaledBy(t, cmd, syscall.SIGTERM, &stderr)
	if _, err := os.Stat(done); err != nil {
		t.Fatalf("done marker: %v; the forwarded copy interrupted --on-shutdown; stderr = %q", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "type=hook event=shutdown state=exit exit_code=0") {
		t.Fatalf("stderr = %q, want --on-shutdown to end with state=exit", stderr.String())
	}
}

// TestSubprocessSecondTerminationSignalAfterStopKeepsFirst is the §8.4
// regression: once the forwarder stops listening, a different termination
// signal must not take its default action before the first one is re-raised.
// --on-ready hangs the process up, the shutdown hook completes, and SIGTERM is
// then sent at the injection point right after the unsubscribe, where a plain
// signal.Stop leaves SIGTERM unsubscribed. On Linux the signal is delivered
// synchronously to the calling thread at that point. On other Unix systems it
// is sent to the process, so delivery there is not synchronous and detecting a
// regression is probabilistic; a correct implementation still passes
// deterministically. The parent must observe SIGHUP.
func TestSubprocessSecondTerminationSignalAfterStopKeepsFirst(t *testing.T) {
	directory := t.TempDir()
	shutdownMarker := filepath.Join(directory, "shutdown.marker")
	injectionMarker := filepath.Join(directory, "injection.marker")
	cmd := exec.Command(os.Args[0], "--on-ready", "kill -HUP $PPID; exec sleep 20",
		"--on-shutdown", "echo shutdown > "+unixQuote(shutdownMarker))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), testChildModeEnv+"="+testChildSecondSignalAfterStop,
		testChildMarkerEnv+"="+injectionMarker, "GORACE=atexit_sleep_ms=0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	requireSignaledBy(t, cmd, syscall.SIGHUP, &stderr)
	if _, err := os.Stat(injectionMarker); err != nil {
		t.Fatalf("injection marker: %v; the second signal was not sent at the injection point", err)
	}
	if got := readMarker(t, shutdownMarker); got != "shutdown\n" {
		t.Fatalf("shutdown marker = %q, want the shutdown hook to run", got)
	}
}
