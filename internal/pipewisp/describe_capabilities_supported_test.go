//go:build aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris || windows

package pipewisp

// This file pins the --describe capabilities on builds that support --events-fd.

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestDescribeCapabilitiesAdvertiseEventsFD(t *testing.T) {
	var output bytes.Buffer
	if err := printDescription(&output); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(output.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"events_fd": map[string]any{"profile": "best-effort"}}
	if !reflect.DeepEqual(doc.Capabilities, want) {
		t.Fatalf("capabilities=%#v want=%#v", doc.Capabilities, want)
	}
}
