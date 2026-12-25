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
	out io.Writer
	//declscope:shared(test)
	terminated chan struct{}
	//declscope:private
	once sync.Once
	//declscope:private
	abandoned atomic.Int32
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

// diagnosticWriteTestHook runs in Write before it waits for the underlying
// writer, with the gate and the bytes being written. Process tests use it to
// learn that a stderr write was issued, so they can signal a process whose
// write is stalled without sleeping, and to hold the write until the gate has
// seen the signal. It is set from _test.go files only.
var diagnosticWriteTestHook func(gate *diagnosticGate, p []byte)

func (gate *diagnosticGate) Write(p []byte) (int, error) {
	if hook := diagnosticWriteTestHook; hook != nil {
		hook(gate, p)
	}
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

// keepTerminationSignals is set by Main, which ends the process after the
// final decision. Stopping the forwarder then keeps the termination signals
// caught instead of restoring their default action. It stays false for Run,
// which returns to a caller that owns the process and its signal handling.
var keepTerminationSignals bool

// forwardDeliveryTestHook runs in the forwarder after a signal is recorded and
// the gate released, and before the forwarded copy is sent. Tests set it to
// delay that copy. It is set from _test.go files only.
var forwardDeliveryTestHook func()

// forwardSignals subscribes to sigs and delivers them to a tracker. The
// forwarding goroutine is the only one that records a delivered signal, so the
// gate learns about a termination signal even while the goroutine that
// consumes the tracker is blocked in a write. The copy it then sends on the
// tracker's channel is a wake-up for consumers; they do not record it again
// (signalTracker.receive). Only the first signal matters for the final status,
// so a copy that finds the channel full is dropped; it was already recorded.
//
// The returned stop function is idempotent. It unsubscribes first, because
// signal.Stop waits for in-flight deliveries and afterwards a termination
// signal takes Go's default action instead of being parked in raw. It then
// joins the forwarder. A signal still in raw is recorded in the tracker, while
// a copy left in forwarded is only a wake-up and is drained and discarded, since
// it was already recorded. So no signal accepted before Stop is lost. The
// tracker runs it before its final decision (see finishCompletionWithTracker).
//
// When keepTerminationSignals is set, stop also parks sigs: they stay caught,
// and are dropped, until the process exits. Without that, a second termination
// signal arriving after the unsubscribe and before the first one is re-raised
// would end the process by the second signal, although the first one decides
// the status (SPEC §8.4). reraise resets only the signal it raises.
func forwardSignals(gate *diagnosticGate, sigs ...os.Signal) (*signalTracker, func()) {
	raw := make(chan os.Signal, 1)
	forwarded := make(chan os.Signal, 1)
	stopped := make(chan struct{})
	finished := make(chan struct{})
	tracker := &signalTracker{signals: forwarded, forwarded: true}
	signal.Notify(raw, sigs...)
	go func() {
		defer close(finished)
		for {
			select {
			case sig := <-raw:
				// Record before releasing the gate. The write the gate
				// releases belongs to the consumer, which goes on to start
				// hooks; it must find the signal already recorded, not still
				// in flight (see hookRunner.run). Each signal is recorded
				// here exactly once, however late the copy below is sent.
				tracker.remember(sig)
				gate.terminate()
				if forwardDeliveryTestHook != nil {
					forwardDeliveryTestHook()
				}
				select {
				case forwarded <- sig:
				default:
				}
			case <-stopped:
				return
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			if keepTerminationSignals {
				// Subscribe before Stop, so there is no moment without a
				// subscriber. Notify never blocks and drops signals when the
				// channel is full, so nothing needs to read it.
				signal.Notify(make(chan os.Signal, 1), sigs...)
			}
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
				tracker.remember(sig)
				gate.terminate()
			default:
			}
		})
	}
	tracker.quiesce = stop
	return tracker, stop
}
