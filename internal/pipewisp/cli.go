//declscope:private

package pipewisp

// This file parses command-line options and renders the usage text.

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//declscope:shared
type options struct {
	name             string
	nameSet          bool
	eventsFD         int
	eventsFDSet      bool
	showVersion      bool
	showDescription  bool
	dryRun           bool
	verbose          bool
	onReady          string
	onReadySet       bool
	onFirstData      string
	onFirstDataSet   bool
	onShutdown       string
	onShutdownSet    bool
	idle             time.Duration
	idleSet          bool
	hookTimeout      time.Duration
	hookTimeoutSet   bool
	ignoreHookErrors bool
	onIdle           string
	onIdleSet        bool
	onIdleAsync      string
	onIdleAsyncSet   bool
	onResume         string
	onResumeSet      bool
	onResumeAsync    string
	onResumeAsyncSet bool
}

// Keep parsing explicit: option-specific validation and error precedence are public
// contracts, not a grammar generated from the help/description metadata.
//
//declscope:shared
func parseArgs(args []string) (options, bool, error) {
	// -h and --help win over every other argument, wherever they appear and
	// whether or not the rest would parse. Only an exact match counts, so the
	// equals forms (--help=x, --name=-h) stay ordinary arguments (SPEC §3.5).
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return options{}, true, nil
		}
	}
	var opts options

	for i := 0; i < len(args); i++ {
		switch token := args[i]; token {
		case "--describe":
			if len(args) != 1 {
				return options{}, false, fmt.Errorf("--describe cannot be combined with other arguments")
			}
			return options{showDescription: true}, false, nil
		case "--version":
			if len(args) != 1 {
				return options{}, false, fmt.Errorf("--version cannot be combined with other arguments")
			}
			return options{showVersion: true}, false, nil
		case "--dry-run":
			if opts.dryRun {
				return options{}, false, fmt.Errorf("--dry-run specified more than once")
			}
			opts.dryRun = true
		case "--verbose":
			if opts.verbose {
				return options{}, false, fmt.Errorf("--verbose specified more than once")
			}
			opts.verbose = true
		case "--ignore-hook-errors":
			if opts.ignoreHookErrors {
				return options{}, false, fmt.Errorf("--ignore-hook-errors specified more than once")
			}
			opts.ignoreHookErrors = true
		default:
			name, value, inline := strings.Cut(token, "=")
			arg := valueOption{token: token, name: name, value: value, inline: inline, following: args[i+1:]}
			if err := opts.parseValueOption(arg); err != nil {
				return options{}, false, err
			}
			if !inline {
				i++
			}
		}
	}

	if opts.idleSet && opts.idle <= 0 {
		return options{}, false, fmt.Errorf("--idle must be greater than zero")
	}
	if opts.hookTimeoutSet && opts.hookTimeout <= 0 {
		return options{}, false, fmt.Errorf("--hook-timeout must be greater than zero")
	}
	if opts.onIdleSet && !opts.idleSet {
		return options{}, false, fmt.Errorf("--on-idle requires --idle")
	}
	if opts.onIdleAsyncSet && !opts.idleSet {
		return options{}, false, fmt.Errorf("--on-idle.async requires --idle")
	}
	if opts.onResumeSet && !opts.idleSet {
		return options{}, false, fmt.Errorf("--on-resume requires --idle")
	}
	if opts.onResumeAsyncSet && !opts.idleSet {
		return options{}, false, fmt.Errorf("--on-resume.async requires --idle")
	}
	if opts.idleSet && !opts.verbose && !opts.eventsFDSet && !opts.onIdleSet && !opts.onIdleAsyncSet && !opts.onResumeSet && !opts.onResumeAsyncSet {
		return options{}, false, fmt.Errorf("--idle requires --verbose, --events-fd, --on-idle, --on-idle.async, --on-resume, or --on-resume.async")
	}

	return opts, false, nil
}

type valueOption struct {
	token     string
	name      string
	value     string
	inline    bool
	following []string
}

func (opts *options) parseValueOption(arg valueOption) error {
	switch arg.name {
	case "--name":
		value, err := arg.read(opts.nameSet, "-")
		if err != nil {
			return err
		}
		name, err := validateName(value)
		if err != nil {
			return err
		}
		opts.name, opts.nameSet = name, true
	case "--events-fd":
		value, err := arg.read(opts.eventsFDSet, "--")
		if err != nil {
			return err
		}
		fd, err := parseEventsFD(value)
		if err != nil {
			return err
		}
		opts.eventsFD, opts.eventsFDSet = fd, true
	case "--idle":
		return arg.setDuration(&opts.idle, &opts.idleSet)
	case "--hook-timeout":
		return arg.setDuration(&opts.hookTimeout, &opts.hookTimeoutSet)
	case "--on-ready":
		return arg.setCommand(&opts.onReady, &opts.onReadySet)
	case "--on-first-data":
		return arg.setCommand(&opts.onFirstData, &opts.onFirstDataSet)
	case "--on-shutdown":
		return arg.setCommand(&opts.onShutdown, &opts.onShutdownSet)
	case "--on-idle":
		if opts.onIdleAsyncSet {
			return fmt.Errorf("--on-idle and --on-idle.async are mutually exclusive")
		}
		return arg.setCommand(&opts.onIdle, &opts.onIdleSet)
	case "--on-idle.async":
		if opts.onIdleSet {
			return fmt.Errorf("--on-idle and --on-idle.async are mutually exclusive")
		}
		return arg.setCommand(&opts.onIdleAsync, &opts.onIdleAsyncSet)
	case "--on-resume":
		if opts.onResumeAsyncSet {
			return fmt.Errorf("--on-resume and --on-resume.async are mutually exclusive")
		}
		return arg.setCommand(&opts.onResume, &opts.onResumeSet)
	case "--on-resume.async":
		if opts.onResumeSet {
			return fmt.Errorf("--on-resume and --on-resume.async are mutually exclusive")
		}
		return arg.setCommand(&opts.onResumeAsync, &opts.onResumeAsyncSet)
	default:
		if strings.HasPrefix(arg.token, "-") {
			return fmt.Errorf("unknown option %s", arg.token)
		}
		return fmt.Errorf("unexpected positional argument %s", arg.token)
	}
	return nil
}

// Check duplicates before reading the value. Separate names and commands reject
// any leading dash to avoid consuming flags. Durations and FDs reject only
// "--" so signed values reach their type and domain checks.
func (arg valueOption) read(alreadySet bool, flagPrefix string) (string, error) {
	if alreadySet {
		return "", fmt.Errorf("%s specified more than once", arg.name)
	}
	if arg.inline {
		return arg.value, nil
	}
	if len(arg.following) == 0 || strings.HasPrefix(arg.following[0], flagPrefix) {
		return "", fmt.Errorf("missing value for %s", arg.name)
	}
	return arg.following[0], nil
}

func (arg valueOption) setDuration(dst *time.Duration, set *bool) error {
	value, err := arg.read(*set, "--")
	if err != nil {
		return err
	}
	duration, err := parseDuration(value, arg.name)
	if err != nil {
		return err
	}
	*dst, *set = duration, true
	return nil
}

func (arg valueOption) setCommand(dst *string, set *bool) error {
	value, err := arg.read(*set, "-")
	if err != nil {
		return err
	}
	command, err := validateCommand(value, arg.name)
	if err != nil {
		return err
	}
	*dst, *set = command, true
	return nil
}

func parseEventsFD(value string) (int, error) {
	const message = "--events-fd requires a decimal file descriptor from 3 to 2147483647"
	if value == "" {
		return 0, errors.New(message)
	}
	// strconv accepts signs, underscores and other forms that SPEC §3.3 rejects,
	// so check the digits ourselves before converting.
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, errors.New(message)
		}
	}
	// The upper bound is the largest C int: a wider value would wrap onto an
	// unrelated descriptor when it reaches the syscall (SPEC §7.2, Q-13).
	fd, err := strconv.ParseInt(value, 10, 32)
	if err != nil || fd < 3 {
		return 0, errors.New(message)
	}
	return int(fd), nil
}

func parseDuration(value, option string) (time.Duration, error) {
	if strings.TrimSpace(value) == "" {
		return 0, fmt.Errorf("empty duration for %s", option)
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid duration for %s: %w", option, err)
	}
	return duration, nil
}

func validateCommand(command, option string) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", fmt.Errorf("empty command for %s", option)
	}
	return command, nil
}

func validateName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", fmt.Errorf("invalid UTF-8 name for --name")
	}
	if name == "" || !hasNonWhitespaceRune(name) {
		return "", fmt.Errorf("empty name for --name")
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) || isBidiControl(r) || r == '[' || r == ']' {
			return "", fmt.Errorf("invalid name for --name")
		}
	}
	return name, nil
}

func hasNonWhitespaceRune(value string) bool {
	for _, r := range value {
		if !unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func isBidiControl(r rune) bool {
	switch r {
	case '\u061c', '\u200e', '\u200f',
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e',
		'\u2066', '\u2067', '\u2068', '\u2069':
		return true
	default:
		return false
	}
}

//declscope:shared
func printUsage(out io.Writer) error {
	var usage strings.Builder
	usage.WriteString("Usage: pipewisp")
	for _, option := range cliOptions {
		if !option.help || option.exclusive {
			continue
		}
		usage.WriteString(" [" + option.Name)
		if option.metavar != "" {
			usage.WriteString(" " + option.metavar)
		}
		usage.WriteByte(']')
	}
	usage.WriteByte('\n')
	for _, option := range cliOptions {
		if option.help && option.exclusive {
			usage.WriteString("       pipewisp " + option.Name + "\n")
		}
	}
	usage.WriteString("       --events-fd requires a writable nonblocking pipe/FIFO/socket on Unix or writable PIPE_NOWAIT pipe on Windows\n")
	return writeChunk(out, []byte(usage.String()))
}
