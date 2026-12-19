#!/bin/sh
# Stop hook shared by Claude Code (.claude/settings.json) and Codex
# (.codex/hooks.json). When the branch changes Go code, run scripts/check.sh and
# send the agent back to work if it fails. Both clients read a JSON decision from
# stdout, so nothing else may be printed there.
set -u

max_blocks=3
input=$(cat)

# Prefer the checkout the agent is working in, which may be a linked worktree.
root=$(git rev-parse --show-toplevel 2>/dev/null) || root=
[ -x "$root/scripts/check.sh" ] || root=$(dirname "$0")/..
cd "$root" || exit 1

git_dir=$(git rev-parse --absolute-git-dir) || exit 1
passed=$git_dir/agent-check-passed
blocks=$git_dir/agent-check-blocks
log=$git_dir/agent-check.log

# A new turn starts a new budget. Without a limit, a failure the agent cannot
# fix would keep the turn running.
count=0
if printf '%s' "$input" | grep -Eq '"stop_hook_active"[[:space:]]*:[[:space:]]*true'; then
	count=$(cat "$blocks" 2>/dev/null) || count=0
	case $count in '' | *[!0-9]*) count=0 ;; esac
fi

# Print what distinguishes this checkout from the base. Paths stay NUL-separated
# because Git quotes unusual names otherwise.
snapshot() {
	git diff --no-ext-diff --no-textconv --binary "$base" -- "$@" &&
		git ls-files -z --others --exclude-standard -- "$@" >"$tmp/untracked" &&
		xargs -0 git hash-object --no-filters -- <"$tmp/untracked" &&
		cat "$tmp/untracked"
}

# Compare with the merge base so that committed work is checked too. If any step
# fails, leave state empty: the checks then run without skipping or caching.
state=
if tmp=$(mktemp -d); then
	trap 'rm -rf "$tmp"' EXIT
	if base=$(git merge-base HEAD origin/main 2>/dev/null) &&
		snapshot '*.go' go.mod go.sum scripts/check.sh >"$tmp/snapshot" 2>/dev/null; then
		[ -s "$tmp/snapshot" ] || exit 0
		state=$(git hash-object --no-filters -- "$tmp/snapshot") && state="$base $state" || state=
	fi
fi

# Skip content that already passed, for example after a commit or a question.
if [ -n "$state" ] && [ "$state" = "$(cat "$passed" 2>/dev/null)" ]; then
	exit 0
fi

if scripts/check.sh >"$log" 2>&1; then
	[ -z "$state" ] || printf '%s\n' "$state" >"$passed"
	exit 0
fi

if [ "$count" -ge "$max_blocks" ]; then
	printf '%s\n' '{"systemMessage":"scripts/check.sh still fails. The stop hook gave up, so this work is not verified."}'
	exit 0
fi

printf '%s\n' "$((count + 1))" >"$blocks"
printf '%s\n' '{"decision":"block","reason":"scripts/check.sh failed. Its output is in agent-check.log in the directory printed by: git rev-parse --absolute-git-dir. Fix the cause without weakening the checks. If it is outside this task or cannot be fixed here, report the failure and what remains unverified."}'
