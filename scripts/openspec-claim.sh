#!/usr/bin/env bash
# Claim work: check the tier, push the lock and its docs/WORKBOARD.md row in one
# commit, create the worktree.
# Usage: scripts/openspec-claim.sh <work> <agent-name> <model-name> [solo|multi] [options]
#        scripts/openspec-claim.sh <work> <agent-name> --heartbeat
# <work> is a change nobody holds (pbx-parking), or one task of a change that
# is already claimed on the workboard (pbx-voicemail/2.7).
#   --force             override the tier guardrail (never another agent's lock)
#   --arranged          the change's owner agreed to hand you this task
#   --migrations "0052" reserve migration numbers (whole change only)
#   --proto "pbx.proto" name the contract files you will touch (whole change only)
#   --heartbeat         keep your own lock alive (stale after 4 h)
source "$(dirname "${BASH_SOURCE[0]}")/openspec-lib.sh"

mode=multi force=0 heartbeat=0 arranged=0 migrations=none proto=none args=()
while [ $# -gt 0 ]; do
    case "$1" in
        --force) force=1 ;;
        --arranged) arranged=1 ;;
        --heartbeat) heartbeat=1 ;;
        --migrations) migrations="${2:?--migrations needs a value}"; shift ;;
        --proto) proto="${2:?--proto needs a value}"; shift ;;
        solo|multi) mode="$1" ;;
        -*) die "unknown option $1" 2 ;;
        *) args+=("$1") ;;
    esac
    shift
done
[ "${#args[@]}" -eq $((3 - heartbeat)) ] || die "usage: openspec-claim.sh <change-id>[/<task>] <agent-name> <model-name> [solo|multi] [--force]" 2
agent="${args[1]}" model="${args[2]:-}"
set_names "${args[0]}"

fetch

if [ "$heartbeat" -eq 1 ]; then
    owner="$(route field "$BASE_REF" "$work" owner_agent)"
    [ "$owner" = "$agent" ] || die "$work is locked by $owner, not $agent" 4
    status="$(route field "$BASE_REF" "$work" status)"
    update_lock "$status" keep "lock: heartbeat $work ($agent)"
    echo "Heartbeat refreshed: $work"
    exit 0
fi

tier="$(route tier "$BASE_REF" "$work")"
note=""
if [ "$force" -eq 1 ]; then
    route check "$tier" "$agent" "$model" 2>/dev/null || note=", tier check forced"
else
    route check "$tier" "$agent" "$model"
fi
route available "$BASE_REF" "$work" "$agent" "$arranged"
[ ! -e "$wt" ] || die "$wt already exists; nothing was claimed. Look at it before removing it."

json="$(route lock "$work" "$tier" "$agent" "$model" "$mode")"
board="$(route board "$BASE_REF" "$json" "in progress ($model, $mode)" "$migrations" "$proto")"
push_lock "$key" "$json" "$board" "lock: $work ($agent, $model, $tier, $mode$note)" \
    || die "lock push rejected; nothing was changed locally. If another agent pushed first, run openspec-next.sh and pick again. If a hook refused it, run 'make install-hooks'." 5

undo() {
    echo "openspec: could not create the worktree; releasing the lock" >&2
    update_lock delete delete "lock: release $work ($agent, claim failed)"
    exit 1
}
# A takeover continues the branch that is already there.
if git -C "$ROOT" show-ref --verify --quiet "refs/heads/$branch"; then
    git -C "$ROOT" worktree add --quiet "$wt" "$branch" || undo
elif git -C "$ROOT" show-ref --verify --quiet "refs/remotes/origin/$branch"; then
    git -C "$ROOT" worktree add --quiet -b "$branch" "$wt" "origin/$branch" || undo
else
    git -C "$ROOT" worktree add --quiet --no-track -b "$branch" "$wt" "$BASE_REF" || undo
fi

# Tracked hooks, for this worktree only: worktrees on branches without
# .githooks/ would otherwise lose their hooks silently.
if [ -d "$wt/.githooks" ] && [ "$(git -C "$wt" config core.hooksPath || true)" != ".githooks" ]; then
    git -C "$ROOT" config extensions.worktreeConfig true
    git -C "$wt" config --worktree core.hooksPath .githooks
fi

echo "Claimed $work ($tier, $mode) for $agent ($model)"
echo "Worktree: $wt (branch $branch)"
echo "Start a fresh session there. When done: ./scripts/openspec-ship.sh $work $mode"
