//go:build !windows

package pipewisp

// This file verifies that Unix hook cancellation covers ordinary descendants.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHookTimeoutStopsOrdinaryChildAndGrandchild(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	grandchild := filepath.Join(directory, "grandchild.pid")
	childCompleted := filepath.Join(directory, "child.completed")
	grandchildCompleted := filepath.Join(directory, "grandchild.completed")

	command := unixHookProcessTreeCommand(child, grandchild, childCompleted, grandchildCompleted)

	var diagnostics bytes.Buffer
	done, expire := startHookWithControlledTimeout(t, command, &diagnostics, 500*time.Millisecond, nil)
	waitForHookProcessMarker(t, child)
	waitForHookProcessMarker(t, grandchild)
	expire()
	err := <-done
	var timeoutErr *hookTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("hook error = %v, want hook timeout", err)
	}
	waitForUnixHookProcessExit(t, child)
	waitForUnixHookProcessExit(t, grandchild)
	assertHookProcessTreeNotCompleted(t, childCompleted, grandchildCompleted)
}

func TestHookTimeoutWhenChildStopsFirstInProcessGroup(t *testing.T) {
	child := filepath.Join(t.TempDir(), "child.pid")
	command := "sleep 30 & " + unixHookPIDMarkerCommand(child, "$!") + "; wait \"$!\"; exit 0"
	execution, err := startHookExecution(command, hookContext{event: "ready"}, io.Discard, nil)
	if err != nil {
		t.Fatalf("startHookExecution() error = %v", err)
	}
	pgid := execution.hook.Process.Pid
	defer execution.close()
	stopped := false
	defer func() {
		if !stopped {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-execution.waitDone
		}
	}()

	waitForHookProcessMarker(t, child)
	childPID, err := strconv.Atoi(readMarker(t, child))
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child PID %d: %v", childPID, err)
	}

	killGroup := execution.boundary.killGroup
	execution.boundary.killGroup = func(pgid int) error {
		// Deliver the group kill to the child first, once the shell can
		// no longer resume and exit successfully.
		if err := waitForUnixHookStop(pgid); err != nil {
			// Wait4 may have collected a terminal status. Carry the test
			// failure through the boundary error so Cmd.Wait does not have
			// to supply a process state in that case.
			return errors.Join(fmt.Errorf("shell was not stopped before group SIGKILL: %w", err), killGroup(pgid))
		}
		if err := syscall.Kill(childPID, syscall.SIGKILL); err != nil {
			t.Errorf("child SIGKILL error = %v", err)
		}
		return killGroup(pgid)
	}

	err = execution.stopSyncHook(time.Second, nil)
	stopped = true
	var timeoutErr *hookTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("stopSyncHook() error = %v, want hook timeout", err)
	}
}

func waitForUnixHookStop(pid int) error {
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		var status syscall.WaitStatus
		waited, err := syscall.Wait4(pid, &status, syscall.WUNTRACED|syscall.WNOHANG, nil)
		if err != nil && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if waited == pid {
			// BSD WaitStatus can report SIGSTOP as Continued. Without
			// WCONTINUED, the only nonterminal result here is a stop.
			if !status.Exited() && !status.Signaled() {
				return nil
			}
			return fmt.Errorf("wait status = %#x, want SIGSTOP", status)
		}
		select {
		case <-deadline.C:
			return errors.New("waiting for SIGSTOP timed out")
		case <-ticker.C:
		}
	}
}

func TestHookGroupStopFailureStillReapsShell(t *testing.T) {
	execution, err := startHookExecution("exec sleep 30", hookContext{event: "ready"}, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer execution.close()
	execution.boundary.killGroup = func(int) error { return syscall.EPERM }
	done := make(chan error, 1)
	go func() {
		done <- execution.stopSyncHook(time.Second, nil)
	}()
	select {
	case err := <-done:
		var boundaryErr *hookBoundaryStopError
		if !errors.As(err, &boundaryErr) || !errors.Is(err, syscall.EPERM) {
			t.Fatalf("stopSyncHook() error = %v, want boundary stop EPERM", err)
		}
		if !processStateKilledByPipewisp(execution.hook.ProcessState) {
			t.Fatalf("shell state = %v, want SIGKILL", execution.hook.ProcessState)
		}
	case <-time.After(2 * time.Second):
		_ = execution.hook.Process.Kill()
		<-done
		t.Fatal("group stop failure left the shell stopped without reaping it")
	}
}

func TestHookTimeoutStopsSingleProcess(t *testing.T) {
	for attempt := 1; attempt <= 20; attempt++ {
		err := executeHookWithControl("exec sleep 30", hookContext{event: "ready"}, io.Discard, 5*time.Millisecond, nil, nil)
		var timeoutErr *hookTimeoutError
		if !errors.As(err, &timeoutErr) {
			t.Fatalf("attempt %d: hook error = %v, want hook timeout", attempt, err)
		}
	}
}

func TestHookSignalStopsOrdinaryChildAndGrandchild(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	grandchild := filepath.Join(directory, "grandchild.pid")
	childCompleted := filepath.Join(directory, "child.completed")
	grandchildCompleted := filepath.Join(directory, "grandchild.completed")
	command := unixHookProcessTreeCommand(child, grandchild, childCompleted, grandchildCompleted)

	signals := make(chan os.Signal, 1)
	tracker := &signalTracker{signals: signals}
	var diagnostics bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- executeHookWithControl(command, hookContext{event: "ready"}, &diagnostics, 0, tracker, nil)
	}()
	waitForHookProcessMarker(t, child)
	waitForHookProcessMarker(t, grandchild)
	signals <- os.Interrupt

	var signalErr *hookSignalError
	select {
	case err := <-done:
		if !errors.As(err, &signalErr) {
			t.Fatalf("executeHookWithControl() error = %v, want hook interruption", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executeHookWithControl() did not stop after signal")
	}
	waitForUnixHookProcessExit(t, child)
	waitForUnixHookProcessExit(t, grandchild)
	assertHookProcessTreeNotCompleted(t, childCompleted, grandchildCompleted)
}

func TestHookTimeoutPreservesExternalRootSIGKILL(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	completed := filepath.Join(directory, "child.completed")
	root := filepath.Join(directory, "root.pid")
	childCommand := "sleep 1" + hookMarkerCommand(completed)
	command := unixHookPIDMarkerCommand(root, "$$") + "; sh -c " + unixQuote(childCommand) + " & " + unixHookPIDMarkerCommand(child, "$!") + "; kill -KILL $$"

	var diagnostics bytes.Buffer
	done, expire := startHookWithControlledTimeout(t, command, &diagnostics, 100*time.Millisecond, nil)
	waitForHookProcessMarker(t, child)
	// Observe the external kill before timeout can stop the boundary itself.
	waitForUnixHookProcessExit(t, root)
	expire()

	err := <-done
	var processErr *hookProcessError
	if !errors.As(err, &processErr) {
		t.Fatalf("hook error = %v, want externally killed hook process", err)
	}
	signal, signaled := processStateSignal(processErr.state)
	if !signaled || signal != syscall.SIGKILL {
		t.Fatalf("hook process state = %v, want SIGKILL", processErr.state)
	}
	waitForUnixHookProcessExit(t, child)
	assertHookProcessTreeNotCompleted(t, completed)
}

func TestHookBoundaryKilledRootUsesPostWaitState(t *testing.T) {
	naturalExit := exec.Command("/bin/sh", "-c", "exit 0")
	if err := naturalExit.Run(); err != nil {
		t.Fatalf("natural exit command error = %v", err)
	}
	if (&hookBoundary{}).killedRoot(naturalExit.ProcessState) {
		t.Fatal("killedRoot() = true for a naturally exited root")
	}

	killedRoot := exec.Command("/bin/sh", "-c", "kill -KILL $$")
	if err := killedRoot.Run(); err == nil {
		t.Fatal("killed root command unexpectedly succeeded")
	}
	if !(&hookBoundary{}).killedRoot(killedRoot.ProcessState) {
		t.Fatal("killedRoot() = false for a SIGKILL root")
	}
	if (&hookBoundary{rootExited: true}).killedRoot(killedRoot.ProcessState) {
		t.Fatal("killedRoot() = true after the root was observed exited")
	}
}

func TestHookSignalStopsDescendantAfterRootNaturalExit(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	completed := filepath.Join(directory, "completed")
	childCommand := unixHookPIDMarkerCommand(child, "$$") + "; sleep 2" + hookMarkerCommand(completed)
	command := "sh -c " + unixQuote(childCommand) + " &"

	signals := make(chan os.Signal, 1)
	tracker := &signalTracker{signals: signals}
	var diagnostics bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- executeHookWithControl(command, hookContext{event: "ready"}, &diagnostics, 0, tracker, nil)
	}()
	waitForHookProcessMarker(t, child)
	// The direct shell has naturally exited while its background child keeps
	// the diagnostic descriptor open inside the process group.
	time.Sleep(50 * time.Millisecond)
	signals <- os.Interrupt

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("executeHookWithControl() error = %v, want natural exit", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executeHookWithControl() did not finish after signal")
	}
	waitForUnixHookProcessExit(t, child)
	if _, statErr := os.Stat(completed); !os.IsNotExist(statErr) {
		t.Fatalf("descendant completion marker exists after signal: err = %v", statErr)
	}
}

func TestAsyncHookRetainsBoundaryAfterRootNaturalExit(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	completed := filepath.Join(directory, "completed")
	childCommand := unixHookPIDMarkerCommand(child, "$$") + "; sleep 3" + hookMarkerCommand(completed)
	command := "sh -c " + unixQuote(childCommand) + " &"

	manager := newAsyncHookManager(io.Discard)
	defer manager.stopAndWait()
	manager.start("on-idle", command, hookContext{event: "idle"}, 0)
	waitForHookProcessMarker(t, child)
	// Let Cmd.Wait reach the old WaitDelay path after the root shell exits.
	time.Sleep(hookWaitDelay + 100*time.Millisecond)
	manager.stopAndWait()
	waitForUnixHookProcessExit(t, child)
	if _, err := os.Stat(completed); err == nil {
		t.Fatalf("descendant completion marker exists after async shutdown")
	}
}

func TestAsyncHookRetainsBoundaryWithClosedOutput(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	completed := filepath.Join(directory, "completed")
	childCommand := unixHookPIDMarkerCommand(child, "$$") + "; sleep 3" + hookMarkerCommand(completed)
	command := "sh -c " + unixQuote(childCommand) + " >/dev/null 2>&1 &"

	var diagnostics bytes.Buffer
	manager := newAsyncHookManager(&diagnostics)
	defer manager.stopAndWait()
	manager.start("on-idle", command, hookContext{event: "idle"}, 0)
	waitForHookProcessMarker(t, child)
	// The child marker alone does not prove the root has exited. Allow Cmd.Wait
	// to finish so shutdown exercises a completed root with a live descendant.
	time.Sleep(hookWaitDelay + 100*time.Millisecond)
	manager.mu.Lock()
	retained := len(manager.hooks)
	manager.mu.Unlock()
	if retained != 1 {
		t.Fatalf("async hook count = %d, want retained boundary", retained)
	}
	manager.stopAndWait()
	waitForUnixHookProcessExit(t, child)
	if _, err := os.Stat(completed); err == nil {
		t.Fatal("descendant completion marker exists after async shutdown")
	}
	if strings.Contains(diagnostics.String(), "on-idle hook failed") {
		t.Fatalf("diagnostics = %q, shutdown cancellation must not be a hook failure", diagnostics.String())
	}
}

func TestAsyncHookRetainedChildTimeoutReportsTimeout(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	completed := filepath.Join(directory, "completed")
	rootExited := filepath.Join(directory, "root.pid")
	childCommand := unixHookPIDMarkerCommand(child, "$$") + "; sleep 5" + hookMarkerCommand(completed)
	command := unixHookPIDMarkerCommand(rootExited, "$$") + "; sh -c " + unixQuote(childCommand) + " >/dev/null 2>&1 &"
	events := make(chan string, 16)
	var diagnostics bytes.Buffer
	reporter := newVerboseReporter(io.MultiWriter(&diagnostics, &eventChannelWriter{label: "diagnostics", events: events}), true)
	manager := newAsyncHookManager(reporter)
	defer manager.stopAndWait()
	manager.start("on-idle", command, hookContext{event: "idle"}, time.Hour)
	hook := onlyAsyncHook(t, manager)
	waitForHookProcessMarker(t, child)
	waitForHookProcessMarker(t, rootExited)
	waitForUnixHookProcessExit(t, rootExited)
	expireAsyncHookTimeout(hook)
	waitForEvent(t, events, "type=hook event=idle state=timeout")
	manager.stopAndWait()
	waitForUnixHookProcessExit(t, child)
	got := diagnostics.String()
	if !strings.Contains(got, "type=hook event=idle state=timeout") {
		t.Fatalf("diagnostics = %q, missing timeout record", got)
	}
	if !strings.Contains(got, "on-idle hook failed: hook timed out") {
		t.Fatalf("diagnostics = %q, missing timeout diagnostic", got)
	}
}

func TestAsyncHookShutdownReportsNaturalDirectFailureOnce(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	rootExited := filepath.Join(directory, "root.exited")
	childCommand := unixHookPIDMarkerCommand(child, "$$") + "; sleep 3"
	command := "sh -c " + unixQuote(childCommand) + " & " + unixHookPIDMarkerCommand(rootExited, "$$") + "; exit 7"
	var diagnostics bytes.Buffer
	manager := newAsyncHookManager(&diagnostics)
	defer manager.stopAndWait()
	manager.start("on-idle", command, hookContext{event: "idle"}, 0)
	waitForHookProcessMarker(t, child)
	waitForHookProcessMarker(t, rootExited)
	// The marker is written before the root exits; wait for the root so shutdown
	// cannot race with and kill its natural failure.
	waitForUnixHookProcessExit(t, rootExited)
	// The descendant keeps the hook output descriptors open, so Cmd.Wait has
	// not reported the already-finished non-zero root until cleanup stops it.
	manager.stopAndWait()
	waitForUnixHookProcessExit(t, child)

	got := diagnostics.String()
	if count := strings.Count(got, "on-idle hook failed:"); count != 1 {
		t.Fatalf("direct failure diagnostics = %d, want exactly one; diagnostics = %q", count, got)
	}
	if !strings.Contains(got, "on-idle hook failed: exit status 7") {
		t.Fatalf("diagnostics = %q, missing natural direct failure", got)
	}
}

func TestAsyncHookTimeoutReportsNaturalDirectFailureSeparately(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child.pid")
	rootExited := filepath.Join(directory, "root.pid")
	childCommand := unixHookPIDMarkerCommand(child, "$$") + "; sleep 3"
	command := "sh -c " + unixQuote(childCommand) + " & " + unixHookPIDMarkerCommand(rootExited, "$$") + "; while [ ! -e " + unixQuote(child) + " ]; do sleep 0.01; done; exit 7"
	events := make(chan string, 16)
	var diagnostics bytes.Buffer
	reporter := newVerboseReporter(io.MultiWriter(&diagnostics, &eventChannelWriter{label: "diagnostics", events: events}), true)
	manager := newAsyncHookManager(reporter)
	defer manager.stopAndWait()
	manager.start("on-idle", command, hookContext{event: "idle"}, time.Hour)
	hook := onlyAsyncHook(t, manager)
	waitForHookProcessMarker(t, child)
	waitForHookProcessMarker(t, rootExited)
	waitForUnixHookProcessExit(t, rootExited)
	// Expire after the root exits so cleanup preserves its natural failure.
	expireAsyncHookTimeout(hook)
	waitForEvent(t, events, "type=hook event=idle state=timeout")
	manager.stopAndWait()
	waitForUnixHookProcessExit(t, child)

	got := diagnostics.String()
	if count := strings.Count(got, "on-idle hook failed:"); count != 2 {
		t.Fatalf("failure diagnostics = %d, want direct failure and timeout; diagnostics = %q", count, got)
	}
	if !strings.Contains(got, "on-idle hook failed: exit status 7") {
		t.Fatalf("diagnostics = %q, missing natural direct failure", got)
	}
	if !strings.Contains(got, "on-idle hook failed: hook timed out") {
		t.Fatalf("diagnostics = %q, missing timeout diagnostic", got)
	}
}

func TestHookCancellationDoesNotStopUnrelatedProcess(t *testing.T) {
	unrelated := exec.Command("sleep", "3")
	if err := unrelated.Start(); err != nil {
		t.Fatalf("unrelated Start() error = %v", err)
	}
	defer func() {
		_ = unrelated.Process.Kill()
		_ = unrelated.Wait()
	}()

	directory := t.TempDir()
	command := unixHookProcessTreeCommand(
		filepath.Join(directory, "child.pid"),
		filepath.Join(directory, "grandchild.pid"),
		filepath.Join(directory, "child.completed"),
		filepath.Join(directory, "grandchild.completed"),
	)
	var diagnostics bytes.Buffer
	err := executeHookWithControl(command, hookContext{event: "ready"}, &diagnostics, 20*time.Millisecond, nil, nil)
	var timeoutErr *hookTimeoutError
	if !errors.As(err, &timeoutErr) {
		t.Fatalf("executeHookWithControl() error = %v, want hook timeout", err)
	}
	if err := unrelated.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("unrelated process was stopped: Signal(0) error = %v", err)
	}
}

func unixHookProcessTreeCommand(child, grandchild, childCompleted, grandchildCompleted string) string {
	grandchildCommand := unixHookPIDMarkerCommand(grandchild, "$$") + "; sleep 1" + hookMarkerCommand(grandchildCompleted)
	childCommand := unixHookPIDMarkerCommand(child, "$$") + "; sh -c " + unixQuote(grandchildCommand) + " & wait \"$!\"" + hookMarkerCommand(childCompleted)
	return "sh -c " + unixQuote(childCommand) + " & wait"
}

func unixHookPIDMarkerCommand(path, pid string) string {
	// Publish only complete PIDs so cancellation cannot leave an empty marker.
	temporary := path + ".tmp"
	return "printf '%s' \"" + pid + "\" > " + unixQuote(temporary) + " && mv " + unixQuote(temporary) + " " + unixQuote(path)
}

func waitForHookProcessMarker(t *testing.T, path string) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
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
			t.Fatalf("process marker %q was not created", path)
		}
	}
}

func waitForUnixHookProcessExit(t *testing.T, path string) {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(contents)))
	if err != nil {
		t.Fatalf("Atoi(%q) error = %v", string(contents), err)
	}
	exited := false
	defer func() {
		if !exited {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		err := syscall.Kill(pid, syscall.Signal(0))
		if errors.Is(err, syscall.ESRCH) {
			exited = true
			return
		}
		if err != nil {
			t.Fatalf("Kill(%d, 0) error = %v", pid, err)
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("process %d from %q did not exit", pid, path)
		}
	}
}

func assertHookProcessTreeNotCompleted(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("completion marker %q exists after cancellation: err = %v", path, err)
		}
	}
}
