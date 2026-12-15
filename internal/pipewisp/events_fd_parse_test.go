package pipewisp

// This file tests the accepted textual form and range of --events-fd values.

import (
	"strings"
	"testing"
)

const eventsFDRangeMessage = "--events-fd requires a decimal file descriptor from 3 to 2147483647"

func TestParseEventsFDValue(t *testing.T) {
	accepted := map[string]int{
		"3":          3,
		"003":        3,
		"2147483647": 2147483647,
	}
	rejected := []string{
		"", "+5", "-1", "-3", "2", "0", "2147483648", "4294967299",
		"9223372036854775808", " 3", "3 ", "3a", "0x3", "3_0", "٣",
		"３",
	}
	for value, want := range accepted {
		for _, args := range [][]string{{"--events-fd", value}, {"--events-fd=" + value}} {
			opts, _, err := parseArgs(args)
			if err != nil {
				t.Errorf("parseArgs(%q) error = %v, want success", args, err)
			} else if opts.eventsFD != want || !opts.eventsFDSet {
				t.Errorf("parseArgs(%q) eventsFD = %d (set %v), want %d", args, opts.eventsFD, opts.eventsFDSet, want)
			}
		}
	}
	for _, value := range rejected {
		// A separate value starting with "--" is a missing value (SPEC §3.3),
		// and none of these do.
		for _, args := range [][]string{{"--events-fd", value}, {"--events-fd=" + value}} {
			_, _, err := parseArgs(args)
			if err == nil || err.Error() != eventsFDRangeMessage {
				t.Errorf("parseArgs(%q) error = %v, want %q", args, err, eventsFDRangeMessage)
			}
		}
	}
}

func TestRunRejectsEventsFDValueBeforeReadingInput(t *testing.T) {
	for _, value := range []string{"+5", "-1", "2", "2147483648", "4294967299", " 3", "3a", "٣", ""} {
		source := &writerToReader{data: []byte("payload")}
		var output, diagnostics strings.Builder
		if status := Run([]string{"--events-fd=" + value}, source, &output, &diagnostics); status != 2 {
			t.Errorf("Run(--events-fd=%q) status = %d, want 2", value, status)
		}
		if source.writeToCalled || output.Len() != 0 {
			t.Errorf("Run(--events-fd=%q) processed input", value)
		}
	}
}
