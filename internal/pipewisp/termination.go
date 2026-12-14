package pipewisp

// This file keeps termination-signal cleanup independent of blocked stderr
// writes and forwards subscribed signals to the signal tracker (SPEC §8.4).

import (
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"time"
)

// postTerminationWriteGrace bounds a stderr write started after a termination
// signal. A write that does not finish in time is abandoned, and later writes
// are dropped until it does. Without a bound, a stalled stderr would hold up
// the cleanup that follows the signal (SPEC §8.4, Q-11).
const postTerminationWriteGrace = 100 * time.Millisecond

// diagnosticGate wraps the stderr writer. Before a termination signal each
// write is synchronous for its caller, as documented for --verbose (SPEC
// §11.2.2). Once a signal arrives, a write still blocked in the underlying
// writer is abandoned and its caller returns as if it had succeeded, because
// the callers on the cleanup path (verbose records, dry-run reports, hook
// output forwarding) must not wait for a reader that may never come. The
// abandoned goroutine stays blocked until the writer unblocks or the process
// ends; dropping diagnostics is allowed on termination (shared spec C4.3, C6).
type diagnosticGate struct {
	out        io.Writer
	terminated chan struct{}
	once       sync.Once
	abandoned  atomic.Int32
}

func newDiagnosticGate(out io.Writer) *diagnosticGate {
	return &diagnosticGate{out: out, terminated: make(chan struct{})}
}

// terminate switches the gate to its post-signal mode and releases callers
// blocked in a write.
func (gate *diagnosticGate) terminate() {
	gate.once.Do(func() { close(gate.terminated) })
}

type gatedWrite struct {
	done  chan gatedWriteResult
	state atomic.Int32 // 0 running, 1 abandoned by the caller, 2 finished
}

type gatedWriteResult struct {
	n   int
	err error
}

func (gate *diagnosticGate) Write(p []byte) (int, error) {
	var graceC <-chan time.Time
	var terminatedC <-chan struct{}
	select {
	case <-gate.terminated:
		if gate.abandoned.Load() > 0 {
			return len(p), nil
		}
		timer := time.NewTimer(postTerminationWriteGrace)
		defer timer.Stop()
		graceC = timer.C
	default:
		terminatedC = gate.terminated
	}

	// The goroutine may outlive this call, so it writes its own copy: callers
	// such as exec's output copier reuse their buffer after Write returns.
	buf := append([]byte(nil), p...)
	write := &gatedWrite{done: make(chan gatedWriteResult, 1)}
	go func() {
		n, err := gate.out.Write(buf)
		write.done <- gatedWriteResult{n, err}
		if !write.state.CompareAndSwap(0, 2) {
			gate.abandoned.Add(-1)
		}
	}()

	select {
	case result := <-write.done:
		return result.n, result.err
	case <-terminatedC:
	case <-graceC:
	}
	if write.state.CompareAndSwap(0, 1) {
		gate.abandoned.Add(1)
		return len(p), nil
	}
	result := <-write.done
	return result.n, result.err
}

// forwardSignalsTestHook runs inside the stop function after signal.Stop and
// before the forwarder is joined. Tests set it to place a signal in raw at the
// moment the last delivery could otherwise be lost.
var forwardSignalsTestHook func(raw chan<- os.Signal)

// forwardSignals subscribes to sigs and delivers them to a tracker. The
// forwarding goroutine only receives and forwards, so the gate learns about a
// termination signal even while the goroutine that consumes the tracker is
// blocked in a write. Only the first signal matters for the final status, so a
// signal that finds the tracker's channel full is dropped.
//
// The returned stop function is idempotent. It unsubscribes first, because
// signal.Stop waits for in-flight deliveries and afterwards a termination
// signal takes Go's default action instead of being parked in raw. It then
// joins the forwarder and moves whatever is left in raw and forwarded into the
// tracker, so no signal accepted before Stop is lost. The tracker runs it
// before its final decision (see finishCompletionWithTracker).
func forwardSignals(gate *diagnosticGate, sigs ...os.Signal) (*signalTracker, func()) {
	raw := make(chan os.Signal, 1)
	forwarded := make(chan os.Signal, 1)
	stopped := make(chan struct{})
	finished := make(chan struct{})
	signal.Notify(raw, sigs...)
	go func() {
		defer close(finished)
		for {
			select {
			case sig := <-raw:
				gate.terminate()
				select {
				case forwarded <- sig:
				default:
				}
			case <-stopped:
				return
			}
		}
	}()
	tracker := &signalTracker{signals: forwarded}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			signal.Stop(raw)
			if forwardSignalsTestHook != nil {
				forwardSignalsTestHook(raw)
			}
			close(stopped)
			<-finished
			// Forwarded first: it holds the earlier signal, and only the
			// first one decides the status.
			tracker.poll()
			select {
			case sig := <-raw:
				gate.terminate()
				tracker.remember(sig)
			default:
			}
		})
	}
	tracker.quiesce = stop
	return tracker, stop
}
