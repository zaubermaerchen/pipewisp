//go:build !(aix || android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || solaris || windows)

package pipewisp

// This file pins the empty --describe capabilities on builds without --events-fd.

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestDescribeCapabilitiesEmptyWithoutEventsFD(t *testing.T) {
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
	if !reflect.DeepEqual(doc.Capabilities, map[string]any{}) {
		t.Fatalf("capabilities=%#v want empty object", doc.Capabilities)
	}
}
