package pipewisp

// This file runs idle/resume hooks without blocking stream processing.

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

type asyncHookManager struct {
	diagnostics io.Writer
	reporter    *verboseReporter
	events      *eventEmitter
	dryRun      bool

	//declscope:shared(test)
	mu sync.Mutex
	//declscope:shared(test)
	hooks map[*asyncHook]struct{}
	//declscope:private
	shutdown chan struct{}
	//declscope:private
	stopped bool
}

type asyncHook struct {
	manager      *asyncHookManager
	name         string
	event        string
	started      time.Time
	timeout      time.Duration
	timeoutTimer *time.Timer
	execution    *hookExecution
	done         chan struct{}
}

const asyncHookProcessPollInterval = 10 * time.Millisecond

func newAsyncHookManager(diagnostics io.Writer) *asyncHookManager {
	reporter := verboseForWriter(diagnostics)
	if reporter == nil {
		diagnostics = &synchronizedWriter{out: diagnostics}
	}
	return &asyncHookManager{
		diagnostics: diagnostics,
		reporter:    reporter,
		hooks:       make(map[*asyncHook]struct{}),
		shutdown:    make(chan struct{}),
	}
}

func (manager *asyncHookManager) start(name, command string, context hookContext, timeout time.Duration) {
	manager.mu.Lock()
	if manager.stopped {
		manager.mu.Unlock()
		return
	}
	// Shutdown must wait for startup and registration so every launched hook
	// belongs to its cleanup snapshot.
	if manager.dryRun {
		if manager.events != nil {
			manager.events.emitSideEffect(context.event, command, false, "dry-run")
		}
		reportDryRun(manager.diagnostics, name, command)
		manager.mu.Unlock()
		return
	}
	if manager.reporter != nil {
		manager.reporter.hookStart(context.event)
	}
	var started time.Time
	var timeoutTimer *time.Timer
	var onStarted func()
	if timeout > 0 {
		onStarted = func() {
			timeoutTimer = time.NewTimer(timeout)
		}
	}
	execution, err := startHookExecutionWithCallbacks(command, context, manager.diagnostics, func() {
		started = time.Now()
	}, onStarted)
	if err != nil {
		startErr := &hookStartError{err: err}
		if manager.events != nil {
			manager.events.emitSideEffect(context.event, command, false, "start-failed")
		}
		if manager.reporter != nil {
			manager.reporter.hookEnd(context.event, started, startErr)
		}
		reportDiagnostic(manager.diagnostics, fmt.Errorf("%s hook failed: %w", name, startErr))
		manager.mu.Unlock()
		return
	}
	hook := &asyncHook{
		manager:      manager,
		name:         name,
		event:        context.event,
		started:      started,
		timeout:      timeout,
		timeoutTimer: timeoutTimer,
		execution:    execution,
		done:         make(chan struct{}),
	}
	manager.hooks[hook] = struct{}{}
	manager.mu.Unlock()
	go manager.wait(hook)
	if manager.events != nil {
		manager.events.emitSideEffect(context.event, command, true, "")
	}
}

func (manager *asyncHookManager) wait(hook *asyncHook) {
	defer func() {
		hook.execution.close()
		manager.mu.Lock()
		delete(manager.hooks, hook)
		manager.mu.Unlock()
		close(hook.done)
	}()

	timer := hook.timeoutTimer
	if timer == nil && hook.timeout > 0 {
		timer = time.NewTimer(hook.timeout)
	}
	var timeoutC <-chan time.Time
	if timer != nil {
		timeoutC = timer.C
		defer timer.Stop()
	}

	var err error
	cancelled := false
	waitDone := (<-chan error)(hook.execution.waitDone)
	var waitErr error
	var processErr error
	waitReceived := false
	directFailureReported := false
	trackingFailureReported := false
	var descendantTicker *time.Ticker
	var descendantC <-chan time.Time
	checkBoundary := func() bool {
		running, checkErr := hook.execution.boundary.hasRunningProcesses()
		if checkErr != nil {
			if !trackingFailureReported {
				reportDiagnostic(hook.manager.diagnostics, fmt.Errorf("%s hook cleanup tracking failed: %w", hook.name, checkErr))
				trackingFailureReported = true
			}
			// If process tracking is unavailable, retain ownership until the
			// timeout or shutdown can make a bounded cleanup attempt.
			return true
		}
		return running
	}
	observeWait := func(result error) bool {
		waitErr = result
		waitReceived = true
		waitDone = nil
		processErr = hook.execution.processError(result)
		if processErr != nil {
			reportDiagnostic(hook.manager.diagnostics, fmt.Errorf("%s hook failed: %w", hook.name, processErr))
			directFailureReported = true
		}
		return checkBoundary()
	}
	stop := func() hookStopResult {
		// An observed direct exit can still leave descendants in the boundary.
		// Collect a ready result now, but stop the boundary in either case.
		recoveredErr, received := waitErr, waitReceived
		if !received {
			select {
			case recoveredErr = <-waitDone:
				received = true
			default:
			}
		}
		result := hook.execution.stopAndWait(recoveredErr, received)
		if !waitReceived && result.processErr != nil && !hook.execution.boundary.killedRoot(hook.execution.hook.ProcessState) {
			reportDiagnostic(hook.manager.diagnostics, fmt.Errorf("%s hook failed: %w", hook.name, result.processErr))
			directFailureReported = true
		}
		return result
	}
	finished := false
	for !finished {
		select {
		case result := <-waitDone:
			if !observeWait(result) {
				err = processErr
				finished = true
				continue
			}
			if descendantTicker == nil {
				descendantTicker = time.NewTicker(asyncHookProcessPollInterval)
				descendantC = descendantTicker.C
			}
		case <-descendantC:
			if !checkBoundary() {
				err = processErr
				finished = true
			}
		case <-timeoutC:
			select {
			case <-hook.manager.shutdown:
				err = stop().shutdownOutcome()
				cancelled = true
				finished = true
				continue
			default:
			}
			if !waitReceived {
				select {
				case result := <-waitDone:
					if !observeWait(result) {
						err = processErr
						finished = true
					}
				default:
				}
			} else if !checkBoundary() {
				err = processErr
				finished = true
			}
			if finished {
				continue
			}
			select {
			case <-hook.manager.shutdown:
				err = stop().shutdownOutcome()
				cancelled = true
			default:
				err = stop().asyncTimeoutOutcome(hook.timeout)
			}
			finished = true
		case <-hook.manager.shutdown:
			err = stop().shutdownOutcome()
			cancelled = true
			finished = true
		}
	}
	if descendantTicker != nil {
		descendantTicker.Stop()
	}
	if hook.manager.reporter != nil {
		hook.manager.reporter.hookEnd(hook.event, hook.started, err)
	}
	reportAsyncHookBoundaryStopError(hook.manager.diagnostics, hook.name, err)
	if err != nil && !cancelled {
		var timeoutErr *hookTimeoutError
		var signalErr *hookSignalError
		var boundaryErr *hookBoundaryStopError
		if !directFailureReported || errors.As(err, &timeoutErr) || errors.As(err, &signalErr) || errors.As(err, &boundaryErr) {
			reportDiagnostic(hook.manager.diagnostics, fmt.Errorf("%s hook failed: %w", hook.name, err))
		}
	}
}

func (result hookStopResult) shutdownOutcome() error {
	if result.boundaryErr != nil {
		return result.boundaryErr
	}
	return result.processErr
}

func (result hookStopResult) asyncTimeoutOutcome(timeout time.Duration) error {
	// A natural exit can empty the boundary between the final check and stop.
	// Only report a timeout if the boundary still owned a process.
	if result.boundaryDone {
		return result.processErr
	}
	timeoutErr := &hookTimeoutError{duration: timeout}
	var stopErr *hookBoundaryStopError
	if errors.As(result.boundaryErr, &stopErr) {
		return errors.Join(timeoutErr, stopErr)
	}
	return timeoutErr
}

func reportAsyncHookBoundaryStopError(diagnostics io.Writer, name string, err error) {
	var stopErr *hookBoundaryStopError
	if errors.As(err, &stopErr) {
		reportDiagnostic(diagnostics, fmt.Errorf("%s hook cleanup failed: %w", name, stopErr))
	}
}

func (manager *asyncHookManager) stopAndWait() {
	manager.mu.Lock()
	if !manager.stopped {
		manager.stopped = true
		// Publish cancellation with stopped so a ready timeout cannot win the
		// shutdown race after the manager has begun teardown.
		close(manager.shutdown)
	}
	hooks := make([]*asyncHook, 0, len(manager.hooks))
	for hook := range manager.hooks {
		hooks = append(hooks, hook)
	}
	manager.mu.Unlock()

	for _, hook := range hooks {
		<-hook.done
	}
}

type synchronizedWriter struct {
	mu  sync.Mutex
	out io.Writer
}

func (writer *synchronizedWriter) Write(p []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.out.Write(p)
}
