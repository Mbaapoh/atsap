#!/usr/bin/env bash
# Quiet verification of a change: one line per step, and on failure only the
# last 40 lines of the failing step. Full log: /tmp/openspec-verify-<change-id>[-<task>].log
# Usage: scripts/openspec-verify.sh <change-id>[/<task>]
# For one task, only that task has to be ticked.
# Integration, e2e and rig tiers are separate (docs/COLLABORATION.md §4-§6).
source "$(dirname "${BASH_SOURCE[0]}")/openspec-lib.sh"

[ $# -eq 1 ] || die "usage: openspec-verify.sh <change-id>[/<task>]" 2
set_names "$1"
id="${work%%/*}"
log="/tmp/openspec-verify-$key.log"

# Verify the checkout we are in if it is on the change's branch, else its worktree.
tree="$(git rev-parse --show-toplevel 2>/dev/null || echo "$ROOT")"
case "$(git -C "$tree" branch --show-current)" in
    */"$id"|*/"$id"-*) ;;
    *) tree="$wt"
       [ -d "$tree" ] || die "not on a branch of $id, and there is no $tree" ;;
esac
cd "$tree"

# The machine cannot take two race runs at once: wait for the other one.
exec 9>/tmp/atsapbx-verify.lock
flock -n 9 || { echo "waiting for another verify run..."; flock -w 3600 9 || die "still busy after an hour"; }
: > "$log"

# An archived change keeps its tasks under changes/archive/<date>-<id>/.
tasks="openspec/changes/$id/tasks.md"
[ -f "$tasks" ] || tasks="$(find openspec/changes/archive -path "*-$id/tasks.md" 2>/dev/null | sort | tail -1)"
[ -n "$tasks" ] || die "no tasks.md for $id"
open="$(route open "$tasks" "$work")"
if [ -n "$open" ]; then
    echo "FAIL tasks: $(wc -l <<<"$open") unchecked in $tasks"
    head -10 <<<"$open" | cut -c1-120
    exit 1
fi
echo "ok   tasks"

# Use the pinned toolchains directly: `mise exec` can hang (HANDOFF.md §6).
mise="${MISE_DATA_DIR:-$HOME/.local/share/mise}/installs"
go_version="$(sed -n 's/^go = "\(.*\)"/\1/p' .mise.toml)"
node_version="$(sed -n 's/^node = "\(.*\)"/\1/p' console/mise.toml)"
for bin in "$mise/go/$go_version/bin" "$mise/node/$node_version/bin"; do
    [ ! -d "$bin" ] || PATH="$bin:$PATH"
done
unset GOROOT # a shell set up for another Go version would break the pinned one
export GOFLAGS="${GOFLAGS:--mod=mod}"
[ -d console/node_modules ] || die "console/node_modules is missing: (cd console && npm ci)"

step() {
    local name="$1" dir="$2" start
    shift 2
    start="$(wc -l < "$log")"
    if (cd "$dir" && "$@") >> "$log" 2>&1; then
        echo "ok   $name"
    else
        echo "FAIL $name (last 40 lines; full log: $log)"
        tail -n "+$((start + 1))" "$log" | tail -40
        exit 1
    fi
}

step "go vet" api go vet ./...
step "go lint" api golangci-lint run --build-tags integration,e2e ./...
step "go test -race" api go test -race ./...
step "tsc" console npx --no-install tsc --noEmit
step "console lint" console npm run --silent lint
step "vitest" console npx --no-install vitest run --reporter=dot
echo "verified $work at $(git rev-parse --short HEAD)"
