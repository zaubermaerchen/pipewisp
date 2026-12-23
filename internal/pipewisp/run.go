// Package pipewisp implements the pipewisp CLI runtime and stream lifecycle.
package pipewisp

// This file owns the public CLI runtime entry point and its lifecycle wiring.

import (
	"fmt"
	"io"
	"os"
)

// exitUsage is the status for pre-start validation errors (SPEC §3.6, §10).
const exitUsage = 2

// metaOutputStatus maps the write result of --help, --version or --describe to
// an exit status. A downstream disconnect is a normal end, judged the same way
// as for the stream, and writes no diagnostic; any other write error is
// reported and exits 1 (SPEC §10). The report is bounded like a pre-start
// diagnostic: the process exits right after it, and a stalled stderr must not
// hold the exit.
func metaOutputStatus(diagnostics io.Writer, err error) int {
	if err == nil || isDownstreamDisconnect(err) {
		return 0
	}
	reportPreStartDiagnostic(diagnostics, err)
	return 1
}

// Run executes pipewisp with the supplied command-line arguments and streams.
// It returns the process exit status without calling os.Exit. The process
// entry point must call SubscribeSIGPIPE before Main or Run.
func Run(args []string, in io.Reader, out, diagnostics io.Writer) int {
	status, _ := runArgs(args, in, out, diagnostics)
	return status
}

// exitProcess is replaceable by tests; Main is the only caller.
var exitProcess = os.Exit

// Main is the process entry point. It runs pipewisp and ends the process. When
// a termination signal decided the outcome, it re-raises that signal after the
// cleanup, so the parent observes a termination by the signal; exit(128+n) is
// only the fallback if the process survives (SPEC §8.2, Q-2, Q-18). Windows
// has no re-raise and exits with the status (SPEC §8.5).
func Main(args []string, in io.Reader, out, diagnostics io.Writer) {
	// Main ends the process, so the termination signals may stay caught until
	// then (see keepTerminationSignals). The reset only matters when a test
	// replaces exitProcess.
	keepTerminationSignals = true
	defer func() { keepTerminationSignals = false }()
	finishProcess(runArgs(args, in, out, diagnostics))
}

func finishProcess(status int, sig os.Signal) {
	if sig != nil {
		reraise(sig)
	}
	exitProcess(status)
}

// runArgs returns the exit status and, when a termination signal decided it,
// that signal.
func runArgs(args []string, in io.Reader, out, diagnostics io.Writer) (int, os.Signal) {
	opts, help, err := parseArgs(args)
	if err != nil {
		reportPreStartDiagnostic(diagnostics, err)
		return exitUsage, nil
	}
	if help {
		return metaOutputStatus(diagnostics, printUsage(out)), nil
	}
	if opts.showDescription {
		return metaOutputStatus(diagnostics, printDescription(out)), nil
	}
	if opts.showVersion {
		return metaOutputStatus(diagnostics, printVersion(out)), nil
	}
	return runWithOptionsSignal(opts, in, out, diagnostics)
}

func run(in io.Reader, out io.Writer, diagnostics io.Writer) int {
	return runWithOptions(options{}, in, out, diagnostics)
}

func runWithOptions(opts options, in io.Reader, out io.Writer, diagnostics io.Writer) int {
	status, _ := runWithOptionsSignal(opts, in, out, diagnostics)
	return status
}

func runWithOptionsSignal(opts options, in io.Reader, out io.Writer, diagnostics io.Writer) (int, os.Signal) {
	// Pre-start errors bypass the gate and the reporters and write to the
	// caller's stderr directly: they exit before any signal is subscribed, and
	// their write has its own bound (SPEC §3.6).
	stderr := diagnostics
	// Every stderr write goes through the gate so a stalled stderr cannot hold
	// up the cleanup after a termination signal (SPEC §8.4).
	gate := newDiagnosticGate(diagnostics)
	diagnostics = gate
	state := newLifecycleState()
	countedOut := state.writer(out)
	reporter := newNamedVerboseReporter(diagnostics, opts.name, opts.verbose)
	if opts.verbose || opts.nameSet || opts.dryRun {
		diagnostics = reporter
	}
	asyncHooks := newAsyncHookManager(diagnostics)
	if asyncHooks.reporter == nil {
		diagnostics = asyncHooks.diagnostics
	}
	if opts.eventsFDSet {
		if err := validateEventDescriptor(opts.eventsFD); err != nil {
			reportPreStartDiagnostic(stderr, fmt.Errorf("invalid --events-fd %d: %w", opts.eventsFD, err))
			return exitUsage, nil
		}
		emitter, err := openEventEmitter(opts.eventsFD, asyncHooks.diagnostics)
		if err != nil {
			reportPreStartDiagnostic(stderr, err)
			return exitUsage, nil
		}
		state.events = emitter
		defer state.events.close()
	}
	asyncHooks.events = state.events
	asyncHooks.dryRun = opts.dryRun

	// Subscribe before ready so a signal during readiness is retained for final status selection.
	tracker, stopSignals := subscribePassthroughSignals(gate)
	defer stopSignals()

	hooks := &hookRunner{opts: opts, diagnostics: diagnostics, tracker: tracker, events: state.events}
	stream := streamRun{state: state, reporter: reporter, hooks: hooks, asyncHooks: asyncHooks}

	readyErr := stream.ready()
	if sig := tracker.poll(); sig != nil {
		// Skip copying, but keep delivery active so a second signal can stop
		// --on-shutdown.
		return stream.shutdown(in, completion{signal: sig}, nil)
	}
	if readyErr != nil {
		// A standalone ready failure excludes shutdown (SPEC §6.7). Drain
		// delivery before the last read so a signal in flight decides the exit.
		if tracker.quiesce != nil {
			tracker.quiesce()
		}
		if sig := tracker.poll(); sig != nil {
			return signalExitCode(sig), sig
		}
		return 1, nil
	}

	if opts.idleSet {
		done := runIdleCopy(opts, in, countedOut, hooks, state, asyncHooks)
		return stream.shutdown(in, done, nil)
	}
	done, firstData := stream.copyPlain(in, countedOut)
	return stream.shutdown(in, done, firstData)
}

// streamRun holds the services shared by the ready, copy, and shutdown phases.
type streamRun struct {
	state      *lifecycleState
	reporter   *verboseReporter
	hooks      *hookRunner
	asyncHooks *asyncHookManager
}

func (r *streamRun) recordEvent(context hookContext) {
	r.reporter.event(context)
	r.state.emit(context.event)
}

func (r *streamRun) ready() error {
	context := r.state.snapshot("ready", "")
	r.recordEvent(context)
	if r.hooks.opts.onReadySet {
		return r.hooks.run("on-ready", r.hooks.opts.onReady, context)
	}
	return nil
}

func (r *streamRun) copyPlain(in io.Reader, out io.Writer) (completion, *firstDataReader) {
	hooks, state := r.hooks, r.state
	opts := hooks.opts
	var firstData *firstDataReader
	copyDone := make(chan error, 1)
	input := in
	if opts.onFirstDataSet || opts.verbose || state.events != nil {
		firstData = &firstDataReader{
			reader:   in,
			finished: make(chan struct{}),
			hook: func(context hookContext) error {
				if !opts.onFirstDataSet {
					return nil
				}
				context = hookContextForInvocation(state, "first-data", context, opts.verbose)
				return hooks.run("on-first-data", opts.onFirstData, context)
			},
		}
		if opts.verbose || state.events != nil {
			firstData.event = func() hookContext {
				context := state.snapshot("first-data", "")
				r.recordEvent(context)
				return context
			}
		}
		input = firstData
	}
	go func() {
		// Track write errors on the side instead of wrapping the source, so
		// an unobserved copy keeps the source's own WriterTo fast path.
		sink := &outputWriter{Writer: out}
		_, err := io.Copy(sink, input)
		copyDone <- sink.copyError(err)
	}()
	return hooks.tracker.waitForCopy(copyDone), firstData
}

// firstData is nil unless copyPlain installed a reader to observe first data.
func (r *streamRun) shutdown(in io.Reader, done completion, firstData *firstDataReader) (int, os.Signal) {
	// Completion has now selected the lifecycle event and reason. Freeze the
	// public cleanup context before diagnostics, signal cancellation, or hook
	// coordination can add time or allow more writes to finish.
	shutdownContext := snapshotShutdownContext(r.state, done)
	if done.signal != nil {
		if firstData != nil && firstData.cancel() {
			// A signal can interrupt the wait while the first-data hook is
			// running. Wait for that hook so cleanup never overlaps it.
			<-firstData.finished
		}
		closeInput(in)
	}
	r.asyncHooks.stopAndWait()
	// Keep the snapshot above at the completion-selection point, but defer its
	// record until an in-flight first-data hook has finished writing its own
	// terminal and failure diagnostics. This preserves lifecycle output order
	// without changing the context observed by the shutdown hook.
	r.recordEvent(shutdownContext)
	if firstData != nil {
		done.firstDataHookFailed = firstData.hookFailed()
	}

	hooks := r.hooks
	var runShutdown func() error
	if hooks.opts.onShutdownSet {
		runShutdown = func() error {
			return hooks.run("on-shutdown", hooks.opts.onShutdown, shutdownContext)
		}
	}
	status := finishCompletionWithTracker(done, runShutdown, hooks.diagnostics, hooks.tracker)
	// finishCompletionWithTracker stopped signal delivery and drained it
	// before its final decision, so a signal that arrived during cleanup is
	// included and decides the final status (Q-12).
	if sig := hooks.tracker.firstSignal(); sig != nil {
		return status, sig
	}
	return status, done.signal
}

func closeInput(in io.Reader) {
	// Closing an interruptible input can unblock a copy waiting to read.
	if closer, ok := in.(io.Closer); ok {
		_ = closer.Close()
	}
}

func snapshotShutdownContext(state *lifecycleState, done completion) hookContext {
	return state.snapshot("shutdown", completionReason(done))
}

func hookContextForInvocation(state *lifecycleState, event string, observed hookContext, verbose bool) hookContext {
	if verbose {
		return observed
	}
	return state.snapshot(event, "")
}

func reportDiagnostic(diagnostics io.Writer, err error) {
	if reporter := verboseForWriter(diagnostics); reporter != nil {
		reporter.report(err)
		return
	}
	_, _ = fmt.Fprintf(diagnostics, "pipewisp: %v\n", err)
}
