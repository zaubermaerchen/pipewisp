# pipewisp

```text
             ~
          ~
       ~
──────╂────────────────▶
      │
   pipewisp
      ✦
```

**Pass the stream through. Let lifecycle side effects drift away.**

`pipewisp` is a transparent lifecycle observer for pipelines.

Think `pv`, but instead of displaying throughput, it runs hooks when
a stream becomes ready, receives its first data, or shuts down—and,
with `--idle`, when it goes idle or resumes. An optional event stream reports
those lifecycle transitions as JSONL on a dedicated file descriptor.

## Concept

```mermaid
flowchart LR
    producer[Producer] -->|stdin| pipewisp[pipewisp]
    pipewisp -->|stdout · unchanged bytes| consumer[Consumer]

    pipewisp -. lifecycle .-> hooks[Hooks]
    hooks --> effects[Side effects]
```

The solid path is the data path: stdout contains only the original stream bytes
in their original order. Hooks branch from lifecycle events; their stdout and
stderr are both directed to pipewisp's stderr. Lifecycle-boundary hooks run
synchronously, while idle/resume hooks can opt into best-effort asynchronous
execution with `.async`.

This README covers installation and everyday usage. See
[docs/SPEC.md](docs/SPEC.md) (in Japanese) for the precise contract: option
semantics, lifecycle and event ordering, hook execution, signal handling, the
`--describe` shape, and the `--verbose` record format.

## Related pipeline tools

`pipewisp` is one of the [pipeline tools](https://github.com/zaubermaerchen/docs/blob/main/pipeline-tools/README.md),
small composable tools that make the flow of a Unix pipeline observable and
controllable. The list of tools and their roles is kept there.

## Install and build

From a checkout:

```sh
go install ./cmd/pipewisp
go build -o pipewisp ./cmd/pipewisp
```

The module can also be installed directly:

```sh
go install github.com/zaubermaerchen/pipewisp/cmd/pipewisp@latest
```

`khsier` is no longer bundled with pipewisp. It is maintained and documented
in its [own repository](https://github.com/zaubermaerchen/khsier). Install it separately:

```sh
go install github.com/zaubermaerchen/khsier/cmd/khsier@latest
```

## Download releases

Tagged binaries are available from the repository's
[GitHub Releases](https://github.com/zaubermaerchen/pipewisp/releases). Each
release provides these seven archives: `linux_amd64`, `linux_arm64`,
`linux_armv6`, `darwin_amd64`, `darwin_arm64`, `windows_amd64`, and
`windows_arm64`.

Download the archive for your platform and verify it with the accompanying
checksums file before extracting it. For example, on Linux:

Replace `vX.Y.Z` with the release tag you downloaded (for example, `v0.8.0`).

```sh
version=vX.Y.Z
archive="pipewisp_${version}_linux_amd64.tar.gz"
grep -F -- "  $archive" SHA256SUMS > "$archive.sha256" || exit 1
sha256sum -c "$archive.sha256"
```

On macOS, replace the final command with
`shasum -a 256 -c "$archive.sha256"`. On Windows
PowerShell:

```powershell
$version = "vX.Y.Z"
$archive = "pipewisp_${version}_windows_amd64.zip"
$expected = (Get-Content SHA256SUMS | Where-Object { $_ -like "*  $archive" }).Split()[0]
$actual = (Get-FileHash -Algorithm SHA256 $archive).Hash.ToLowerInvariant()
if ($actual -ne $expected) { throw "checksum mismatch: $archive" }
```

For releases after `v0.8.0`, verify the archive's build provenance before
extracting it. With the GitHub CLI and the shell variables from the Linux
example above, check that the release workflow built the archive from the
expected tag:

```sh
gh attestation verify "$archive" \
  --repo zaubermaerchen/pipewisp \
  --source-ref "refs/tags/$version" \
  --signer-workflow zaubermaerchen/pipewisp/.github/workflows/release.yml
```

If you know the expected commit, add `--source-digest "$commit"` with
`commit` set to the full commit SHA.

Each release archive contains the `pipewisp` binary, `LICENSE`, `README.md`, and `docs/SPEC.md`.

## Usage

```text
pipewisp --describe
pipewisp --version
pipewisp [--name NAME] [--events-fd FD] [--dry-run] [--verbose] [--on-ready COMMAND] [--on-first-data COMMAND] [--on-shutdown COMMAND] [--idle DURATION] [--on-idle COMMAND] [--on-idle.async COMMAND] [--on-resume COMMAND] [--on-resume.async COMMAND] [--hook-timeout DURATION] [--ignore-hook-errors]
```

Each option may be given at most once, in the `--option VALUE` or
`--option=VALUE` form. `--version` and `--describe` must be used by themselves,
and `-h` or `--help` anywhere in the arguments (as an exact argument; `--help=x`
is not) takes precedence over every other argument. A name or command that begins with `-` must use the equals form.
Durations are Go durations such as `250ms` or `2s` and must be positive.

```sh
producer | pipewisp --on-ready 'printf "started\n"' --on-shutdown 'printf "stopped\n"'
producer | pipewisp --on-first-data 'printf "observed\n"'
producer | pipewisp --idle 2s --on-idle 'printf "idle\n"' --on-resume 'printf "active\n"'
producer | pipewisp --idle 2s --on-idle.async 'notify-idle' --on-resume.async 'notify-active'
producer | pipewisp --hook-timeout=5s --on-ready 'prepare' --on-shutdown 'cleanup'
producer | pipewisp --ignore-hook-errors --on-ready 'notify-start' --on-shutdown 'notify-stop'
producer | pipewisp --events-fd 3 --idle 2s # FD 3 is a preopened nonblocking observation pipe
producer | pipewisp --name relay --verbose | pipewisp --name notify --verbose
```

### Lifecycle and hooks

| Event | When | Hook |
| --- | --- | --- |
| `ready` | At startup, before any input is read | `--on-ready` |
| `first-data` | The first non-empty read, before those bytes are written | `--on-first-data` |
| `idle` | With `--idle`, the next read took longer than the duration | `--on-idle`, `--on-idle.async` |
| `resume` | With `--idle`, data arrived after an idle interval | `--on-resume`, `--on-resume.async` |
| `shutdown` | After EOF, an I/O error, downstream disconnect, or a handled signal | `--on-shutdown` |

`--idle` needs at least one of `--verbose`, `--events-fd`, or an idle/resume
hook. Hooks run synchronously through `/bin/sh -c` (Unix) or `cmd.exe /C`
(Windows), except the `.async` idle/resume forms, which start the command and
keep copying. Hook stdin is empty, and hook stdout and stderr both go to
pipewisp's stderr; stdout carries the passthrough stream only. `--hook-timeout`
bounds each invocation. By default a hook failure is strict and stops or fails
the run as described below; `--ignore-hook-errors` turns ordinary hook failures
and timeouts into diagnostics. `--dry-run` reports each hook as `[DRY RUN]`
without starting it. Hook commands run through a shell, so never pass untrusted
or unsanitized strings.

Each hook receives these environment variables, replacing any inherited values
of the same names:

| Variable | Value |
| --- | --- |
| `PIPEWISP_EVENT` | `ready`, `first-data`, `idle`, `resume`, or `shutdown` |
| `PIPEWISP_BYTES` | Cumulative bytes successfully written to passthrough stdout, including partial writes. |
| `PIPEWISP_DURATION_MILLISECONDS` | Elapsed whole milliseconds since the lifecycle started. The `ready` hook always receives `0`. |
| `PIPEWISP_REASON` | Set only for `shutdown`: `eof`, `signal`, `broken-pipe`, or `io-error`. Omitted for other events and when shutdown follows a failed `--on-first-data`. |

### Event stream

`--events-fd FD` (decimal digits only, 3 to 2147483647) writes one JSONL record per lifecycle
transition (`event` and an RFC3339Nano `timestamp`), plus a `side-effect` record
for each configured hook, to a descriptor you own:

```json
{"event":"ready","timestamp":"2025-01-01T00:00:00Z"}
{"event":"side-effect","type":"execute-command","trigger":"ready","command":"prepare","executed":true,"timestamp":"2025-01-01T00:00:00Z"}
```

Event delivery uses the `best-effort` profile: writes never wait for the reader, and the first
write failure (including a short write) disables further events with one
warning on stderr while the stream and hooks continue. Consequently:

- On Unix the descriptor must be a writable FIFO, pipe, or socket that already
  has `O_NONBLOCK`; on Windows it must be a writable pipe handle in
  `PIPE_NOWAIT` mode. Pipewisp checks this at startup and exits with status `2`
  otherwise. Keep that mode and drain the reader while pipewisp runs.
- Pipewisp never changes the descriptor's mode (`O_NONBLOCK`, `PIPE_NOWAIT`). It
  duplicates the descriptor for its own use. Hooks inherit neither the
  duplicate nor your descriptor: on Unix pipewisp sets close-on-exec on both.
  That flag is per process, so the descriptor in your own process is unaffected
  and stays inheritable there; on Windows hooks receive only the standard
  handles.
- A short write can leave an incomplete final record. Readers must discard a
  last line that does not end in a newline.
- Records carry no shutdown reason; use `--verbose` or `PIPEWISP_REASON` for it.

### Verbose diagnostics

`--verbose` writes human-readable lifecycle and hook records to stderr, without
changing stdout. `--name NAME` changes the prefix to `pipewisp[NAME]:`.

```text
pipewisp: type=event event=ready bytes=0 elapsed_ms=0
pipewisp: type=event event=first-data bytes=0 elapsed_ms=125
pipewisp: type=hook event=idle state=start
pipewisp: type=hook event=idle state=exit exit_code=0 duration_ms=6
pipewisp: type=event event=shutdown reason=eof bytes=8192 elapsed_ms=6140
```

Verbose output is for people, not a stable machine interface; its fields and
order may change. The record format is documented in
[docs/SPEC.md](docs/SPEC.md) (in Japanese).

### Exit status

| Cause | Status |
| --- | ---: |
| Normal EOF, or downstream broken pipe (EPIPE on a write to stdout; also on Windows) | 0 |
| `--help`, `--version`, `--describe` succeeded, including a downstream broken pipe on their output | 0 |
| A stdin read error (an EPIPE returned by a read is not a downstream disconnect), or another stdout write error | 1 |
| A write error on `--help`, `--version`, or `--describe` output other than a broken pipe | 1 |
| A strict hook failure (`--on-ready`, `--on-first-data`, a synchronous idle/resume hook, or `--on-shutdown`) | 1 |
| Argument errors and other pre-start validation errors, including `--events-fd` | 2 |
| SIGINT, SIGTERM, or SIGHUP (Unix) | Terminated by that signal (see below) |
| Ctrl+C (Windows) | 130 |

On Unix, a termination signal (SIGINT, SIGTERM, or SIGHUP) ends pipewisp by
that same signal: after cleanup it restores the signal's default action and
raises it again, so a parent that inspects the wait status sees a death by the
signal rather than a plain exit. A shell reports this as 128 plus the signal
number (130, 143, or 129), the same value as before. Only if the process is
still alive after the re-raise does it exit with that 128+n status. Windows has
no equivalent, so Ctrl+C exits with 130. SIGINT or SIGHUP that was already
ignored when pipewisp started (for example under `nohup`) stays ignored and
does not trigger cleanup. Once a termination signal is accepted, no further
ordinary hooks (including `.async`) start; only `--on-shutdown` runs.

A pre-start error reads no stdin and writes nothing to stdout. Its diagnostic
is one write to stderr that pipewisp waits for at most 200 ms, so a closed or
stalled stderr still gives status `2` (the diagnostic may be lost). `-h` or
`--help` anywhere in the arguments, even where an option expects a value, prints
the usage and exits 0 without validating the other arguments.

`--on-shutdown` runs after EOF, I/O errors, downstream disconnect, and handled
signals (not after `--on-ready` fails on its own without `--ignore-hook-errors`;
if a termination signal cancels `--on-ready`, `--on-shutdown` still runs); a signal status wins over a hook
failure. A termination signal that arrives after shutdown has already begun
(for example while `--on-shutdown` runs after EOF) does not restart cleanup:
`shutdown` and `--on-shutdown` happen at most once and `PIPEWISP_REASON` keeps
the original reason, but the signal decides how the process ends. See
[docs/SPEC.md](docs/SPEC.md) (in Japanese) for the per-hook failure rules and
exact precedence.

On Unix, pipewisp subscribes to SIGPIPE first thing at startup, before it
writes anything, rather than ignoring it. A closed downstream is therefore
reported as an EPIPE write result instead of terminating the process before
cleanup can run, and `--help`, `--version`, and startup diagnostics cannot be
killed by SIGPIPE. Subscribing, unlike ignoring, lets hook processes get the
default SIGPIPE behavior back. EPIPE only describes pipewisp's downstream; it cannot keep a consumer alive, reopen a
closed pipe, or determine how an upstream producer reacts.

## Operational limits

The interface has no configuration files, multiple hooks of the same lifecycle
kind, or general hook-policy framework. The `-v` short form remains unsupported.
Cleanup cannot run after SIGKILL, an unrecoverable process crash, or power
loss, because those conditions do not allow a user-space hook to execute.
Hooks are stopped through a process group (Unix) or Job Object (Windows);
processes that deliberately detach from it are not supervised. A slow or
blocked stderr can delay a synchronous `--verbose` record, and with it hooks
and the rest of normal operation. A termination signal does not wait for a
blocked stdin, stdout, `--events-fd`, or stderr (including `--verbose` and
`--dry-run` records and forwarded hook output): cleanup proceeds, and records
or exit diagnostics that cannot be written are dropped.

## Design principles

For the rationale behind pipewisp's intentionally small, composable core, see
the [Design Principles](https://github.com/zaubermaerchen/pipewisp/wiki/Design-Principles)
Wiki page.
