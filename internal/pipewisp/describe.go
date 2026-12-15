package pipewisp

// This file defines and renders pipewisp's machine-readable CLI description.

import (
	"encoding/json"
	"io"
)

type description struct {
	SchemaVersion   int               `json:"schema_version"`
	Name            string            `json:"name"`
	Version         string            `json:"version"`
	CLISchema       cliDescription    `json:"cli_schema"`
	StreamSemantics streamDescription `json:"stream_semantics"`
	StateMachine    stateDescription  `json:"state_machine"`
	SideEffects     []sideEffect      `json:"side_effects"`
	Capabilities    map[string]any    `json:"capabilities"`
}

type cliDescription struct {
	Options []cliOptionDescription `json:"options"`
}

type cliOptionDescription struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Repeatable  bool     `json:"repeatable"`
	Aliases     []string `json:"aliases,omitempty"`
	Requires    []string `json:"requires,omitempty"`
	RequiresAny []string `json:"requires_any,omitempty"`
	Conflicts   []string `json:"conflicts,omitempty"`
	// Priority "highest" marks --help: it wins over every other argument, so it
	// is not standalone and lists no conflicts (SPEC §3.5, §9).
	Priority string `json:"priority,omitempty"`
}

type streamDescription struct {
	Stdin   streamInterfaceDescription `json:"stdin"`
	Stdout  streamInterfaceDescription `json:"stdout"`
	Stderr  streamInterfaceDescription `json:"stderr"`
	EventFD streamInterfaceDescription `json:"event_fd"`
}

type streamInterfaceDescription struct {
	Role        string `json:"role"`
	Description string `json:"description"`
	Format      string `json:"format,omitempty"`
	Option      string `json:"option,omitempty"`
}

type stateDescription struct {
	InitialState string            `json:"initial_state"`
	InitialEvent string            `json:"initial_event"`
	States       []string          `json:"states"`
	Events       []string          `json:"events"`
	Transitions  []stateTransition `json:"transitions"`
}

type stateTransition struct {
	From  string `json:"from"`
	Event string `json:"event"`
	To    string `json:"to"`
}

type sideEffect struct {
	Type            string `json:"type"`
	Trigger         string `json:"trigger"`
	Option          string `json:"option"`
	Async           bool   `json:"async,omitempty"`
	DryRunSupported bool   `json:"dry_run_supported"`
}

// newCapabilities lists only what this build can do, so it is empty where
// --events-fd is unsupported (SPEC §9, Q-7).
func newCapabilities() map[string]any {
	capabilities := map[string]any{}
	if eventsFDSupported {
		capabilities["events_fd"] = map[string]any{"profile": "best-effort"}
	}
	return capabilities
}

func newDescription() description {
	return description{
		SchemaVersion: 1,
		Name:          "pipewisp",
		Version:       currentVersion(),
		CLISchema:     cliDescription{Options: describeCLIOptions()},
		StreamSemantics: streamDescription{
			Stdin: streamInterfaceDescription{
				Role:        "input",
				Description: "Primary input stream read from stdin.",
			},
			Stdout: streamInterfaceDescription{
				Role:        "passthrough",
				Description: "Primary output stream containing the original input bytes byte-for-byte and in order.",
			},
			Stderr: streamInterfaceDescription{
				Role:        "diagnostics",
				Description: "Diagnostics, warnings, errors, and hook output; it is separate from the passthrough data stream.",
			},
			EventFD: streamInterfaceDescription{
				Role:        "observation",
				Description: "Optional best-effort JSONL lifecycle observations (never block the stream; disabled after the first write failure) on a writable nonblocking Unix pipe/FIFO/socket or writable Windows PIPE_NOWAIT pipe; invalid descriptors exit 2 before processing.",
				Format:      "jsonl",
				Option:      "--events-fd",
			},
		},
		StateMachine: stateDescription{
			InitialState: "ready",
			InitialEvent: "ready",
			States:       []string{"ready", "active", "idle", "shutdown"},
			Events:       []string{"ready", "first-data", "idle", "resume", "shutdown"},
			Transitions: []stateTransition{
				{From: "ready", Event: "first-data", To: "active"},
				{From: "ready", Event: "shutdown", To: "shutdown"},
				{From: "active", Event: "idle", To: "idle"},
				{From: "active", Event: "shutdown", To: "shutdown"},
				{From: "idle", Event: "resume", To: "active"},
				{From: "idle", Event: "shutdown", To: "shutdown"},
			},
		},
		Capabilities: newCapabilities(),
		SideEffects: []sideEffect{
			{Type: "execute-command", Trigger: "ready", Option: "--on-ready", DryRunSupported: true},
			{Type: "execute-command", Trigger: "first-data", Option: "--on-first-data", DryRunSupported: true},
			{Type: "execute-command", Trigger: "shutdown", Option: "--on-shutdown", DryRunSupported: true},
			{Type: "execute-command", Trigger: "idle", Option: "--on-idle", DryRunSupported: true},
			{Type: "execute-command", Trigger: "idle", Option: "--on-idle.async", Async: true, DryRunSupported: true},
			{Type: "execute-command", Trigger: "resume", Option: "--on-resume", DryRunSupported: true},
			{Type: "execute-command", Trigger: "resume", Option: "--on-resume.async", Async: true, DryRunSupported: true},
		},
	}
}

func printDescription(out io.Writer) error {
	// json.Encoder ignores the byte count of its write, so a short write would
	// pass silently. Marshal first and check the write ourselves.
	data, err := json.Marshal(newDescription())
	if err != nil {
		return err
	}
	return writeChunk(out, append(data, '\n'))
}
