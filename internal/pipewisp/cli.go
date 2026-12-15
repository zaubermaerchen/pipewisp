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
		arg := args[i]
		switch {
		case arg == "--describe":
			if len(args) != 1 {
				return options{}, false, fmt.Errorf("--describe cannot be combined with other arguments")
			}
			return options{showDescription: true}, false, nil
		case arg == "--version":
			if len(args) != 1 {
				return options{}, false, fmt.Errorf("--version cannot be combined with other arguments")
			}
			return options{showVersion: true}, false, nil
		case arg == "--dry-run":
			if opts.dryRun {
				return options{}, false, fmt.Errorf("--dry-run specified more than once")
			}
			opts.dryRun = true
		case arg == "--verbose":
			if opts.verbose {
				return options{}, false, fmt.Errorf("--verbose specified more than once")
			}
			opts.verbose = true
		case arg == "--name":
			if opts.nameSet {
				return options{}, false, fmt.Errorf("--name specified more than once")
			}
			value, next, err := parseSeparateName(args, i)
			if err != nil {
				return options{}, false, err
			}
			opts.name, opts.nameSet = value, true
			i = next
		case strings.HasPrefix(arg, "--name="):
			if opts.nameSet {
				return options{}, false, fmt.Errorf("--name specified more than once")
			}
			value, err := validateName(arg[len("--name="):])
			if err != nil {
				return options{}, false, err
			}
			opts.name, opts.nameSet = value, true
		case arg == "--events-fd":
			if opts.eventsFDSet {
				return options{}, false, fmt.Errorf("--events-fd specified more than once")
			}
			value, next, err := parseSeparateEventsFD(args, i)
			if err != nil {
				return options{}, false, err
			}
			opts.eventsFD, opts.eventsFDSet = value, true
			i = next
		case strings.HasPrefix(arg, "--events-fd="):
			if opts.eventsFDSet {
				return options{}, false, fmt.Errorf("--events-fd specified more than once")
			}
			value, err := parseEventsFD(arg[len("--events-fd="):])
			if err != nil {
				return options{}, false, err
			}
			opts.eventsFD, opts.eventsFDSet = value, true
		case arg == "--on-ready":
			if opts.onReadySet {
				return options{}, false, fmt.Errorf("--on-ready specified more than once")
			}
			value, next, err := parseSeparateValue(args, i, "--on-ready")
			if err != nil {
				return options{}, false, err
			}
			opts.onReady, opts.onReadySet = value, true
			i = next
		case strings.HasPrefix(arg, "--on-ready="):
			if opts.onReadySet {
				return options{}, false, fmt.Errorf("--on-ready specified more than once")
			}
			value, err := validateCommand(arg[len("--on-ready="):], "--on-ready")
			if err != nil {
				return options{}, false, err
			}
			opts.onReady, opts.onReadySet = value, true
		case arg == "--on-first-data":
			if opts.onFirstDataSet {
				return options{}, false, fmt.Errorf("--on-first-data specified more than once")
			}
			value, next, err := parseSeparateValue(args, i, "--on-first-data")
			if err != nil {
				return options{}, false, err
			}
			opts.onFirstData, opts.onFirstDataSet = value, true
			i = next
		case strings.HasPrefix(arg, "--on-first-data="):
			if opts.onFirstDataSet {
				return options{}, false, fmt.Errorf("--on-first-data specified more than once")
			}
			value, err := validateCommand(arg[len("--on-first-data="):], "--on-first-data")
			if err != nil {
				return options{}, false, err
			}
			opts.onFirstData, opts.onFirstDataSet = value, true
		case arg == "--on-shutdown":
			if opts.onShutdownSet {
				return options{}, false, fmt.Errorf("--on-shutdown specified more than once")
			}
			value, next, err := parseSeparateValue(args, i, "--on-shutdown")
			if err != nil {
				return options{}, false, err
			}
			opts.onShutdown, opts.onShutdownSet = value, true
			i = next
		case strings.HasPrefix(arg, "--on-shutdown="):
			if opts.onShutdownSet {
				return options{}, false, fmt.Errorf("--on-shutdown specified more than once")
			}
			value, err := validateCommand(arg[len("--on-shutdown="):], "--on-shutdown")
			if err != nil {
				return options{}, false, err
			}
			opts.onShutdown, opts.onShutdownSet = value, true
		case arg == "--hook-timeout":
			if opts.hookTimeoutSet {
				return options{}, false, fmt.Errorf("--hook-timeout specified more than once")
			}
			value, next, err := parseSeparateDuration(args, i, "--hook-timeout")
			if err != nil {
				return options{}, false, err
			}
			opts.hookTimeout, opts.hookTimeoutSet = value, true
			i = next
		case strings.HasPrefix(arg, "--hook-timeout="):
			if opts.hookTimeoutSet {
				return options{}, false, fmt.Errorf("--hook-timeout specified more than once")
			}
			value, err := parseDuration(arg[len("--hook-timeout="):], "--hook-timeout")
			if err != nil {
				return options{}, false, err
			}
			opts.hookTimeout, opts.hookTimeoutSet = value, true
		case arg == "--ignore-hook-errors":
			if opts.ignoreHookErrors {
				return options{}, false, fmt.Errorf("--ignore-hook-errors specified more than once")
			}
			opts.ignoreHookErrors = true
		case arg == "--idle":
			if opts.idleSet {
				return options{}, false, fmt.Errorf("--idle specified more than once")
			}
			value, next, err := parseSeparateDuration(args, i, "--idle")
			if err != nil {
				return options{}, false, err
			}
			opts.idle, opts.idleSet = value, true
			i = next
		case strings.HasPrefix(arg, "--idle="):
			if opts.idleSet {
				return options{}, false, fmt.Errorf("--idle specified more than once")
			}
			value, err := parseDuration(arg[len("--idle="):], "--idle")
			if err != nil {
				return options{}, false, err
			}
			opts.idle, opts.idleSet = value, true
		case arg == "--on-idle":
			if opts.onIdleAsyncSet {
				return options{}, false, fmt.Errorf("--on-idle and --on-idle.async are mutually exclusive")
			}
			if opts.onIdleSet {
				return options{}, false, fmt.Errorf("--on-idle specified more than once")
			}
			value, next, err := parseSeparateValue(args, i, "--on-idle")
			if err != nil {
				return options{}, false, err
			}
			opts.onIdle, opts.onIdleSet = value, true
			i = next
		case strings.HasPrefix(arg, "--on-idle="):
			if opts.onIdleAsyncSet {
				return options{}, false, fmt.Errorf("--on-idle and --on-idle.async are mutually exclusive")
			}
			if opts.onIdleSet {
				return options{}, false, fmt.Errorf("--on-idle specified more than once")
			}
			value, err := validateCommand(arg[len("--on-idle="):], "--on-idle")
			if err != nil {
				return options{}, false, err
			}
			opts.onIdle, opts.onIdleSet = value, true
		case arg == "--on-idle.async":
			if opts.onIdleSet {
				return options{}, false, fmt.Errorf("--on-idle and --on-idle.async are mutually exclusive")
			}
			if opts.onIdleAsyncSet {
				return options{}, false, fmt.Errorf("--on-idle.async specified more than once")
			}
			value, next, err := parseSeparateValue(args, i, "--on-idle.async")
			if err != nil {
				return options{}, false, err
			}
			opts.onIdleAsync, opts.onIdleAsyncSet = value, true
			i = next
		case strings.HasPrefix(arg, "--on-idle.async="):
			if opts.onIdleSet {
				return options{}, false, fmt.Errorf("--on-idle and --on-idle.async are mutually exclusive")
			}
			if opts.onIdleAsyncSet {
				return options{}, false, fmt.Errorf("--on-idle.async specified more than once")
			}
			value, err := validateCommand(arg[len("--on-idle.async="):], "--on-idle.async")
			if err != nil {
				return options{}, false, err
			}
			opts.onIdleAsync, opts.onIdleAsyncSet = value, true
		case arg == "--on-resume":
			if opts.onResumeAsyncSet {
				return options{}, false, fmt.Errorf("--on-resume and --on-resume.async are mutually exclusive")
			}
			if opts.onResumeSet {
				return options{}, false, fmt.Errorf("--on-resume specified more than once")
			}
			value, next, err := parseSeparateValue(args, i, "--on-resume")
			if err != nil {
				return options{}, false, err
			}
			opts.onResume, opts.onResumeSet = value, true
			i = next
		case strings.HasPrefix(arg, "--on-resume="):
			if opts.onResumeAsyncSet {
				return options{}, false, fmt.Errorf("--on-resume and --on-resume.async are mutually exclusive")
			}
			if opts.onResumeSet {
				return options{}, false, fmt.Errorf("--on-resume specified more than once")
			}
			value, err := validateCommand(arg[len("--on-resume="):], "--on-resume")
			if err != nil {
				return options{}, false, err
			}
			opts.onResume, opts.onResumeSet = value, true
		case arg == "--on-resume.async":
			if opts.onResumeSet {
				return options{}, false, fmt.Errorf("--on-resume and --on-resume.async are mutually exclusive")
			}
			if opts.onResumeAsyncSet {
				return options{}, false, fmt.Errorf("--on-resume.async specified more than once")
			}
			value, next, err := parseSeparateValue(args, i, "--on-resume.async")
			if err != nil {
				return options{}, false, err
			}
			opts.onResumeAsync, opts.onResumeAsyncSet = value, true
			i = next
		case strings.HasPrefix(arg, "--on-resume.async="):
			if opts.onResumeSet {
				return options{}, false, fmt.Errorf("--on-resume and --on-resume.async are mutually exclusive")
			}
			if opts.onResumeAsyncSet {
				return options{}, false, fmt.Errorf("--on-resume.async specified more than once")
			}
			value, err := validateCommand(arg[len("--on-resume.async="):], "--on-resume.async")
			if err != nil {
				return options{}, false, err
			}
			opts.onResumeAsync, opts.onResumeAsyncSet = value, true
		case strings.HasPrefix(arg, "-"):
			return options{}, false, fmt.Errorf("unknown option %s", arg)
		default:
			return options{}, false, fmt.Errorf("unexpected positional argument %s", arg)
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

// Separate names and commands reject any leading dash to avoid consuming flags.
// Durations and FDs reject only "--", so signed values reach their existing type
// and domain checks. Equals forms bypass these lexical checks intentionally.
func parseSeparateValue(args []string, optionIndex int, option string) (string, int, error) {
	valueIndex := optionIndex + 1
	if valueIndex >= len(args) || strings.HasPrefix(args[valueIndex], "-") {
		return "", optionIndex, fmt.Errorf("missing value for %s", option)
	}
	value, err := validateCommand(args[valueIndex], option)
	if err != nil {
		return "", optionIndex, err
	}
	return value, valueIndex, nil
}

func parseSeparateName(args []string, optionIndex int) (string, int, error) {
	valueIndex := optionIndex + 1
	if valueIndex >= len(args) || strings.HasPrefix(args[valueIndex], "-") {
		return "", optionIndex, fmt.Errorf("missing value for --name")
	}
	value, err := validateName(args[valueIndex])
	if err != nil {
		return "", optionIndex, err
	}
	return value, valueIndex, nil
}

func parseSeparateEventsFD(args []string, optionIndex int) (int, int, error) {
	valueIndex := optionIndex + 1
	if valueIndex >= len(args) || strings.HasPrefix(args[valueIndex], "--") {
		return 0, optionIndex, fmt.Errorf("missing value for --events-fd")
	}
	value, err := parseEventsFD(args[valueIndex])
	if err != nil {
		return 0, optionIndex, err
	}
	return value, valueIndex, nil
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

func parseSeparateDuration(args []string, optionIndex int, option string) (time.Duration, int, error) {
	valueIndex := optionIndex + 1
	if valueIndex >= len(args) {
		return 0, optionIndex, fmt.Errorf("missing value for %s", option)
	}
	if strings.HasPrefix(args[valueIndex], "--") {
		return 0, optionIndex, fmt.Errorf("missing value for %s", option)
	}
	value, err := parseDuration(args[valueIndex], option)
	if err != nil {
		return 0, optionIndex, err
	}
	return value, valueIndex, nil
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
