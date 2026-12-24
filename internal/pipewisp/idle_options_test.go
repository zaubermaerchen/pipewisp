package pipewisp

// This file tests CLI parsing and validation for idle options.

import (
	"strings"
	"testing"
	"time"
)

func TestParseIdleOptions(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want options
	}{
		{
			name: "separated",
			args: []string{"--idle", "25ms", "--on-idle", "idle", "--on-resume", "resume"},
			want: options{
				idle:        25 * time.Millisecond,
				idleSet:     true,
				onIdle:      "idle",
				onIdleSet:   true,
				onResume:    "resume",
				onResumeSet: true,
			},
		},
		{
			name: "equals",
			args: []string{"--idle=1s", "--on-idle=idle", "--on-resume=resume"},
			want: options{
				idle:        time.Second,
				idleSet:     true,
				onIdle:      "idle",
				onIdleSet:   true,
				onResume:    "resume",
				onResumeSet: true,
			},
		},
		{
			name: "verbose before idle separated",
			args: []string{"--verbose", "--idle", "25ms"},
			want: options{
				idle:    25 * time.Millisecond,
				idleSet: true,
				verbose: true,
			},
		},
		{
			name: "idle before verbose separated",
			args: []string{"--idle", "1s", "--verbose"},
			want: options{
				idle:    time.Second,
				idleSet: true,
				verbose: true,
			},
		},
		{
			name: "verbose before idle equals",
			args: []string{"--verbose", "--idle=2s"},
			want: options{
				idle:    2 * time.Second,
				idleSet: true,
				verbose: true,
			},
		},
		{
			name: "name verbose idle",
			args: []string{"--name", "relay", "--verbose", "--idle=3s"},
			want: options{
				name:    "relay",
				nameSet: true,
				idle:    3 * time.Second,
				idleSet: true,
				verbose: true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, help, err := parseArgs(tt.args)
			if err != nil {
				t.Fatalf("parseArgs() error = %v", err)
			}
			if help {
				t.Fatal("parseArgs() help = true, want false")
			}
			if got != tt.want {
				t.Fatalf("parseArgs() options = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestParseRejectsInvalidIdleOptions(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "duplicate separated", args: []string{"--idle", "1s", "--idle", "2s", "--on-idle", "idle"}, want: "--idle specified more than once"},
		{name: "duplicate equals", args: []string{"--idle=1s", "--idle=2s", "--on-idle", "idle"}, want: "--idle specified more than once"},
		{name: "duplicate on-idle", args: []string{"--idle=1s", "--on-idle", "first", "--on-idle=second"}, want: "--on-idle specified more than once"},
		{name: "duplicate on-resume", args: []string{"--idle=1s", "--on-resume=first", "--on-resume", "second"}, want: "--on-resume specified more than once"},
		{name: "missing duration", args: []string{"--idle", "--on-idle", "idle"}, want: "missing value for --idle"},
		{name: "missing idle hook", args: []string{"--idle=1s", "--on-idle"}, want: "missing value for --on-idle"},
		{name: "missing resume hook", args: []string{"--idle=1s", "--on-resume"}, want: "missing value for --on-resume"},
		{name: "empty duration with verbose", args: []string{"--verbose", "--idle="}, want: "empty duration for --idle"},
		{name: "whitespace duration with verbose", args: []string{"--verbose", "--idle", " \t"}, want: "empty duration for --idle"},
		{name: "invalid duration with verbose", args: []string{"--verbose", "--idle=soon"}, want: "invalid duration for --idle"},
		{name: "zero duration with verbose", args: []string{"--verbose", "--idle=0s"}, want: "--idle must be greater than zero"},
		{name: "negative duration with verbose", args: []string{"--verbose", "--idle", "-1s"}, want: "--idle must be greater than zero"},
		{name: "idle alone", args: []string{"--idle=1s"}, want: "--idle requires --verbose, --events-fd, --on-idle, --on-idle.async, --on-resume, or --on-resume.async"},
		{name: "idle with name alone", args: []string{"--name", "relay", "--idle=1s"}, want: "--idle requires --verbose, --events-fd, --on-idle, --on-idle.async, --on-resume, or --on-resume.async"},
		{name: "hook without idle", args: []string{"--on-idle", "idle"}, want: "--on-idle requires --idle"},
		{name: "empty idle hook", args: []string{"--idle=1s", "--on-idle="}, want: "empty command for --on-idle"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, help, err := parseArgs(tt.args)
			if err == nil {
				t.Fatal("parseArgs() error = nil, want error")
			}
			if help {
				t.Fatal("parseArgs() help = true, want false")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseArgs() error = %q, want substring %q", err, tt.want)
			}
		})
	}
}
