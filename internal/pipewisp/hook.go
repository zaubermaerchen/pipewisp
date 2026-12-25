package pipewisp

// This file executes lifecycle hooks with isolated input and diagnostic output.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	hookEnvEvent                = "PIPEWISP_EVENT"
	hookEnvReason               = "PIPEWISP_REASON"
	hookEnvBytes                = "PIPEWISP_BYTES"
	hookEnvDurationMilliseconds = "PIPEWISP_DURATION_MILLISECONDS"
)

// hookContext is the immutable snapshot exposed to one lifecycle hook.
// durationMilliseconds is captured before the hook process starts, so time
// spent inside a hook is visible only to later lifecycle events.
type hookContext struct {
	event                string
	reason               string
	bytes                int64
	durationMilliseconds int64
}

// hookRunner shares synchronous hook dependencies without owning lifecycle transitions.
type hookRunner struct {
	opts        options
	diagnostics io.Writer
	tracker     *signalTracker
	events      *eventEmitter
}

func (runner *hookRunner) run(name, command string, context hookContext) error {
	diagnostics := runner.diagnostics
	timeout, ignoreErrors, dryRun := runner.opts.hookTimeout, runner.opts.ignoreHookErrors, runner.opts.dryRun
	tracker, events := runner.tracker, runner.events
	// A termination that was already recorded ends the lifecycle, so no
	// ordinary hook starts: a hook that never exits would hold up the cleanup
	// until a second signal. on-shutdown is that cleanup and still runs. A
	// signal that arrives while a hook runs cancels it instead
	// (executeHookObserved). A hook that is not started leaves no verbose
	// record, no side-effect event and no dry-run report (SPEC §8.2, Q-20).
	ordinary := name != "on-shutdown"
	reporter := verboseForWriter(diagnostics)
	if dryRun {
		if ordinary && tracker != nil && tracker.poll() != nil {
			return nil
		}
		if events != nil {
			events.emitSideEffect(context.event, command, false, "dry-run")
		}
		reportDryRun(diagnostics, name, command)
		return nil
	}

	var started time.Time
	startWritten := false
	// The start record is written just before the start attempt, after the
	// observation point of the hook was taken, so a signal that arrives
	// during that write cancels the hook instead of going unnoticed (SPEC
	// §11.2.1).
	beforeStart := func() {
		if reporter != nil {
			reporter.hookStart(context.event)
			startWritten = true
		}
		started = time.Now()
	}
	var err error
	if events == nil {
		err = executeHookObserved(command, context, diagnostics, timeout, tracker, beforeStart, nil, ordinary)
	} else {
		err = executeHookObserved(command, context, diagnostics, timeout, tracker, beforeStart, func(executed bool, reason string) {
			events.emitSideEffect(context.event, command, executed, reason)
		}, ordinary)
	}
	if errors.Is(err, errHookNotStarted) {
		return nil
	}
	if reporter != nil {
		if !startWritten {
			// The failure came before the start attempt; keep the start/end pair.
			reporter.hookStart(context.event)
		}
		reporter.hookEnd(context.event, started, err)
	}
	if err != nil {
		reportDiagnostic(diagnostics, fmt.Errorf("%s hook failed: %w", name, err))
		var signalErr *hookSignalError
		if ignoreErrors && !errors.As(err, &signalErr) {
			return nil
		}
		return err
	}
	return nil
}

func reportDryRun(diagnostics io.Writer, name, command string) {
	command = strconv.Quote(command)
	if reporter := verboseForWriter(diagnostics); reporter != nil {
		reporter.writeDiagnostic("[DRY RUN] %s: %s", name, command)
		return
	}
	_, _ = fmt.Fprintf(diagnostics, "pipewisp: [DRY RUN] %s: %s\n", name, command)
}

type hookTimeoutError struct {
	duration time.Duration
}

func (err *hookTimeoutError) Error() string {
	return fmt.Sprintf("hook timed out after %s", err.duration)
}

type hookSignalError struct {
	signal  os.Signal
	waitErr error
}

type hookStartError struct{ err error }

func (err *hookStartError) Error() string { return err.err.Error() }
func (err *hookStartError) Unwrap() error { return err.err }

type hookBoundaryStopError struct{ err error }

func (err *hookBoundaryStopError) Error() string {
	return fmt.Sprintf("stop hook execution boundary: %v", err.err)
}

func (err *hookBoundaryStopError) Unwrap() error { return err.err }

type hookProcessError struct {
	err   error
	state *os.ProcessState
}

func (err *hookProcessError) Error() string { return err.err.Error() }
func (err *hookProcessError) Unwrap() error { return err.err }

func (err *hookSignalError) Error() string {
	if err.waitErr == nil {
		return fmt.Sprintf("hook interrupted by %v", err.signal)
	}
	return fmt.Sprintf("hook interrupted by %v: %v", err.signal, err.waitErr)
}

func (err *hookSignalError) Unwrap() error {
	return err.waitErr
}

type hookExecution struct {
	boundary *hookBoundary
	hook     *exec.Cmd
	waitDone chan error
}

type hookStopResult struct {
	waitErr      error // Raw Cmd.Wait result, including exec.ErrWaitDelay.
	processErr   error // Normalized direct process failure, if any.
	boundaryErr  error // Boundary failure with the normalized wait error, if any.
	boundaryDone bool  // The boundary reported os.ErrProcessDone.
}

func startHookExecution(command string, context hookContext, diagnostics io.Writer, beforeStart func()) (*hookExecution, error) {
	return startHookExecutionWithCallbacks(command, context, diagnostics, beforeStart, nil)
}

func startHookExecutionWithCallbacks(command string, context hookContext, diagnostics io.Writer, beforeStart, onStarted func()) (*hookExecution, error) {
	hook := newShellCommand(command)
	// Hooks must not consume bytes that belong to the passthrough stream.
	hook.Stdin = nil
	hook.Stdout = diagnostics
	hook.Stderr = diagnostics
	// A shell can leave descendants holding inherited output descriptors after
	// it exits. Bound only that post-exit drain; normal output still drains fully
	// when the descriptors close promptly.
	hook.WaitDelay = hookWaitDelay
	hook.Env = hookEnvironment(context)

	boundary, err := newHookBoundary()
	if err != nil {
		return nil, err
	}
	if beforeStart != nil {
		beforeStart()
	}
	if err := boundary.start(hook); err != nil {
		boundary.close()
		return nil, err
	}
	if onStarted != nil {
		onStarted()
	}
	waitDone := make(chan error, 1)
	go func() {
		// Cmd.Wait owns the output-copy goroutines and uses WaitDelay to bound
		// any descendant-held descriptors while still reaping the direct process.
		waitDone <- hook.Wait()
	}()
	return &hookExecution{boundary: boundary, hook: hook, waitDone: waitDone}, nil
}

func (execution *hookExecution) close() {
	execution.boundary.close()
}

// stopAndWait stops the boundary and collects the direct process result exactly
// once. The caller may already have observed Cmd.Wait, even when the boundary
// still contains descendants. Keep cancellation policy with the caller.
func (execution *hookExecution) stopAndWait(waitErr error, waitReceived bool) hookStopResult {
	stopErr := execution.boundary.stop(execution.hook)
	if !waitReceived {
		waitErr = <-execution.waitDone
	}
	normalizedWaitErr := normalizeHookWaitError(waitErr)
	state := execution.hook.ProcessState
	result := hookStopResult{
		waitErr:      waitErr,
		processErr:   wrapHookProcessError(normalizedWaitErr, state),
		boundaryDone: errors.Is(stopErr, os.ErrProcessDone),
	}
	if stopErr != nil && !result.boundaryDone {
		result.boundaryErr = wrapHookProcessError(errors.Join(&hookBoundaryStopError{err: stopErr}, normalizedWaitErr), state)
	}
	return result
}

func (execution *hookExecution) processError(waitErr error) error {
	return wrapHookProcessError(normalizeHookWaitError(waitErr), execution.hook.ProcessState)
}

func executeHookWithControl(command string, context hookContext, diagnostics io.Writer, timeout time.Duration, tracker *signalTracker, beforeStart func()) error {
	return executeHookObserved(command, context, diagnostics, timeout, tracker, beforeStart, nil, false)
}

// errHookNotStarted reports that an ordinary hook was not started because a
// termination had been recorded. Nothing was written for it.
var errHookNotStarted = errors.New("hook not started: termination recorded")

// executeHookObserved runs one hook under signal and timeout control. With
// skipIfTerminated, the observation point is taken first and a termination
// recorded by then returns errHookNotStarted; any later signal, including one
// that arrives while beforeStart writes diagnostics, cancels the hook.
func executeHookObserved(command string, context hookContext, diagnostics io.Writer, timeout time.Duration, tracker *signalTracker, beforeStart func(), sideEffect func(executed bool, reason string), skipIfTerminated bool) error {
	return executeHookObservedWithTimer(command, context, diagnostics, timeout, tracker, beforeStart, sideEffect, skipIfTerminated, time.NewTimer)
}

func executeHookObservedWithTimer(command string, context hookContext, diagnostics io.Writer, timeout time.Duration, tracker *signalTracker, beforeStart func(), sideEffect func(executed bool, reason string), skipIfTerminated bool, newTimer func(time.Duration) *time.Timer) error {
	if tracker != nil && !skipIfTerminated {
		// A signal accepted before this invocation belongs to the surrounding
		// lifecycle outcome, not to a hook that has not started yet. Drain it
		// before taking this invocation's observation point.
		tracker.poll()
	}
	var signalC <-chan os.Signal
	var signalDone <-chan struct{}
	var signalGeneration uint64
	if tracker != nil {
		signalGeneration, signalDone = tracker.beginHookObservation()
		signalC = tracker.signals
		if skipIfTerminated && tracker.poll() != nil {
			return errHookNotStarted
		}
	}
	var timeoutC <-chan time.Time
	var timer *time.Timer
	var onStarted func()
	if timeout > 0 {
		onStarted = func() {
			timer = newTimer(timeout)
			timeoutC = timer.C
		}
	}
	execution, err := startHookExecutionWithCallbacks(command, context, diagnostics, beforeStart, onStarted)
	if err != nil {
		if sideEffect != nil {
			sideEffect(false, "start-failed")
		}
		return &hookStartError{err: err}
	}
	defer execution.close()
	waitDone := execution.waitDone
	var sideEffectDone <-chan struct{}
	if sideEffect != nil {
		done := make(chan struct{})
		sideEffectDone = done
		// Event writes do not wait for a consumer, but reporting their failure
		// can block on diagnostics. Keep timeout and signal control live while
		// that lifecycle side effect finishes, then wait before returning so the
		// synchronous invocation does not leave a callback goroutine behind.
		go func() {
			defer close(done)
			sideEffect(true, "")
		}()
	}
	complete := func(result error) error {
		if sideEffectDone != nil {
			<-sideEffectDone
		}
		return result
	}

	if timer != nil {
		defer timer.Stop()
	}

	for {
		interrupted := false
		select {
		case err := <-waitDone:
			return complete(execution.processError(err))
		case <-timeoutC:
			if tracker != nil {
				// A signal and the timer may become ready together. Signal status
				// takes precedence when the signal was accepted during this hook.
				tracker.poll()
				interrupted = tracker.generationChanged(signalGeneration)
			}
		case sig := <-signalC:
			tracker.receive(sig)
			// A forwarded copy of a signal recorded before this hook's
			// observation point is not a new signal (Q-12 needs a distinct one).
			if sig == nil || !tracker.generationChanged(signalGeneration) {
				continue
			}
			interrupted = true
		case <-signalDone:
			if !tracker.generationChanged(signalGeneration) {
				continue
			}
			interrupted = true
		}
		// A synchronous hook with a ready wait result has already completed.
		select {
		case waitErr := <-waitDone:
			return complete(execution.processError(waitErr))
		default:
		}
		if interrupted {
			return complete(execution.stopSyncHook(0, tracker.firstSignal()))
		}
		return complete(execution.stopSyncHook(timeout, nil))
	}
}

// stopSyncHook classifies cancellation by whether stopping the boundary killed
// the direct process.
func (execution *hookExecution) stopSyncHook(timeout time.Duration, signal os.Signal) error {
	result := execution.stopAndWait(nil, false)
	if result.boundaryErr != nil {
		return result.boundaryErr
	}
	if result.boundaryDone || !execution.boundary.killedRoot(execution.hook.ProcessState) {
		return result.processErr
	}
	if signal != nil {
		return &hookSignalError{signal: signal, waitErr: result.waitErr}
	}
	return &hookTimeoutError{duration: timeout}
}

const hookWaitDelay = 250 * time.Millisecond

func normalizeHookWaitError(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

func wrapHookProcessError(err error, state *os.ProcessState) error {
	if err == nil {
		return nil
	}
	return &hookProcessError{err: err, state: state}
}

func hookEnvironment(context hookContext) []string {
	parent := os.Environ()
	environment := make([]string, 0, len(parent)+4)
	for _, entry := range parent {
		key := entry
		if separator := strings.IndexByte(entry, '='); separator >= 0 {
			key = entry[:separator]
		}
		if isOwnedHookEnvironmentKey(key) {
			continue
		}
		environment = append(environment, entry)
	}

	environment = append(environment,
		hookEnvEvent+"="+context.event,
		hookEnvBytes+"="+strconv.FormatInt(context.bytes, 10),
		hookEnvDurationMilliseconds+"="+strconv.FormatInt(context.durationMilliseconds, 10),
	)
	if context.event == "shutdown" && context.reason != "" {
		environment = append(environment, hookEnvReason+"="+context.reason)
	}
	return environment
}

func isOwnedHookEnvironmentKey(key string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(key, hookEnvEvent) ||
			strings.EqualFold(key, hookEnvReason) ||
			strings.EqualFold(key, hookEnvBytes) ||
			strings.EqualFold(key, hookEnvDurationMilliseconds)
	}
	switch key {
	case hookEnvEvent, hookEnvReason, hookEnvBytes, hookEnvDurationMilliseconds:
		return true
	default:
		return false
	}
}
