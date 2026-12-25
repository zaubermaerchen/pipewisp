package pipewisp

// This file emits the optional machine-readable lifecycle event stream.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

type lifecycleEventRecord struct {
	Event     string `json:"event"`
	Timestamp string `json:"timestamp"`
}

type sideEffectEventRecord struct {
	Event     string `json:"event"`
	Type      string `json:"type"`
	Trigger   string `json:"trigger"`
	Command   string `json:"command"`
	Executed  bool   `json:"executed"`
	Timestamp string `json:"timestamp"`
	Reason    string `json:"reason,omitempty"`
}

type eventEmitter struct {
	//declscope:shared(test)
	file        *os.File
	diagnostics io.Writer
	//declscope:private
	mu sync.Mutex
	//declscope:private
	disabled bool
	//declscope:private
	closed bool
}

// duplicateEventFileHook is replaceable by tests, which cannot make a valid
// descriptor fail to duplicate without it. It is not part of the public API.
var duplicateEventFileHook = duplicateEventFile

// openEventEmitter duplicates the event descriptor. A failure is a pre-start
// error (SPEC §3.6, §7.2), so the caller reports it as one and the message
// names the option, not the runtime "events disabled" warning; diagnostics
// only receives that later warning.
func openEventEmitter(fd int, diagnostics io.Writer) (*eventEmitter, error) {
	file, err := duplicateEventFileHook(fd)
	if err != nil {
		return nil, fmt.Errorf("set up --events-fd %d: %w", fd, err)
	}
	return &eventEmitter{file: file, diagnostics: diagnostics}, nil
}

func (emitter *eventEmitter) emit(event string) {
	emitter.emitRecord(lifecycleEventRecord{
		Event:     event,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (emitter *eventEmitter) emitSideEffect(trigger, command string, executed bool, reason string) {
	emitter.emitRecord(sideEffectEventRecord{
		Event:     "side-effect",
		Type:      "execute-command",
		Trigger:   trigger,
		Command:   command,
		Executed:  executed,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Reason:    reason,
	})
}

func (emitter *eventEmitter) emitRecord(record any) {
	if emitter == nil {
		return
	}

	emitter.mu.Lock()
	defer emitter.mu.Unlock()
	if emitter.disabled || emitter.closed {
		return
	}

	line, err := json.Marshal(record)
	if err == nil {
		line = append(line, '\n')
		var n int
		n, err = writeEvent(emitter.file, line)
		if err == nil && n != len(line) {
			err = io.ErrShortWrite
		}
	}
	if err != nil {
		emitter.disabled = true
		// The warning goes through the serialized diagnostics writer (stderr is
		// always wrapped by diagnosticGate), from a goroutine so a stalled
		// stderr cannot block the stream path holding emitter.mu.
		go reportDiagnostic(emitter.diagnostics, fmt.Errorf("events disabled: %w", err))
	}
}

func (emitter *eventEmitter) close() {
	if emitter == nil {
		return
	}
	emitter.mu.Lock()
	defer emitter.mu.Unlock()
	if emitter.closed {
		return
	}
	emitter.closed = true
	_ = emitter.file.Close()
}
