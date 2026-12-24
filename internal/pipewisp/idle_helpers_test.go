package pipewisp

// This file provides coordinated test streams and event assertions used by idle and hook tests.

import (
	"io"
	"strings"
	"testing"
	"time"
)

func waitForEvent(t *testing.T, events <-chan string, substring string) string {
	t.Helper()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		select {
		case event := <-events:
			if strings.Contains(event, substring) {
				return event
			}
		case <-deadline.C:
			t.Fatalf("did not observe event containing %q", substring)
			return ""
		}
	}
}

func containsEvent(events []string, substring string) bool {
	for _, event := range events {
		if strings.Contains(event, substring) {
			return true
		}
	}
	return false
}

func eventIndex(events []string, substring string) int {
	for index, event := range events {
		if strings.Contains(event, substring) {
			return index
		}
	}
	return -1
}

type gatedReader struct {
	first       []byte
	second      []byte
	secondReady chan struct{}
	calls       int
}

func (r *gatedReader) Read(p []byte) (int, error) {
	r.calls++
	switch r.calls {
	case 1:
		return copy(p, r.first), nil
	case 2:
		<-r.secondReady
		return copy(p, r.second), nil
	default:
		return 0, io.EOF
	}
}

func (r *gatedReader) releaseSecond() {
	close(r.secondReady)
}

type gatedEOFReader struct {
	first    []byte
	eofReady chan struct{}
	calls    int
}

func (r *gatedEOFReader) Read(p []byte) (int, error) {
	r.calls++
	if r.calls == 1 {
		return copy(p, r.first), nil
	}
	<-r.eofReady
	return 0, io.EOF
}

func (r *gatedEOFReader) releaseEOF() {
	close(r.eofReady)
}

type eventChannelWriter struct {
	label  string
	events chan<- string
}

func (w *eventChannelWriter) Write(p []byte) (int, error) {
	w.events <- w.label + ":" + string(p)
	return len(p), nil
}

type blockingWriter struct {
	entered chan struct{}
	release chan struct{}
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	select {
	case <-w.entered:
	default:
		close(w.entered)
	}
	<-w.release
	return len(p), nil
}

type threeStageReader struct {
	readEntered []chan struct{}
	stages      [][]byte
	gates       []chan struct{}
	index       int
}

func (r *threeStageReader) Read(p []byte) (int, error) {
	if r.index >= len(r.stages) {
		return 0, io.EOF
	}
	index := r.index
	r.index++
	if len(r.readEntered) > index && r.readEntered[index] != nil {
		close(r.readEntered[index])
	}
	if gate := r.gates[index]; gate != nil {
		<-gate
	}
	if data := r.stages[index]; len(data) > 0 {
		return copy(p, data), nil
	}
	return 0, io.EOF
}
