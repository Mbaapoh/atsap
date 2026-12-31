#!/usr/bin/env bash
# Claim an OpenSpec change: check the tier, push the lock, create the worktree.
# Usage: scripts/openspec-claim.sh <change-id> <agent-name> <model-name> [solo|multi] [--force]
#        scripts/openspec-claim.sh <change-id> <agent-name> --heartbeat
# --force overrides the tier guardrail only, never another agent's lock.
# --heartbeat keeps your own lock alive (stale after 4 h).
source "$(dirname "${BASH_SOURCE[0]}")/openspec-lib.sh"

mode=multi force=0 heartbeat=0 args=()
for a in "$@"; do
    case "$a" in
        --force) force=1 ;;
        --heartbeat) heartbeat=1 ;;
        solo|multi) mode="$a" ;;
        -*) die "unknown option $a" 2 ;;
        *) args+=("$a") ;;
    esac
done
[ "${#args[@]}" -eq $((3 - heartbeat)) ] || die "usage: openspec-claim.sh <change-id> <agent-name> <model-name> [solo|multi] [--force]" 2
id="${args[0]}" agent="${args[1]}" model="${args[2]:-}"
require_id "$id"
branch="feat/$id"
wt="$(worktree_of "$id")"

fetch

if [ "$heartbeat" -eq 1 ]; then
    owner="$(route field "$BASE_REF" "$id" owner_agent)"
    [ "$owner" = "$agent" ] || die "$id is locked by $owner, not $agent" 4
    status="$(route field "$BASE_REF" "$id" status)"
    update_lock "$id" "$status" "lock: heartbeat $id ($agent)"
    echo "Heartbeat refreshed: $id"
    exit 0
fi

tier="$(route tier "$BASE_REF" "$id")"
note=""
if [ "$force" -eq 1 ]; then
    route check "$tier" "$agent" "$model" 2>/dev/null || note=", tier check forced"
else
    route check "$tier" "$agent" "$model"
fi
route available "$BASE_REF" "$id"
[ ! -e "$wt" ] || die "$wt already exists; nothing was claimed. Look at it before removing it."

json="$(route lock "$id" "$tier" "$agent" "$model" "$mode")"
push_lock "$id" "$json" "lock: claim $id ($agent, $model, $tier, $mode$note)" \
    || die "lock push rejected; nothing was changed locally. If another agent pushed first, run openspec-next.sh and pick again. If a hook refused it, run 'make install-hooks'." 5

undo() {
    echo "openspec: could not create the worktree; releasing the lock" >&2
    update_lock "$id" delete "lock: release $id ($agent, claim failed)"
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

echo "Claimed $id ($tier, $mode) for $agent ($model)"
echo "Worktree: $wt (branch $branch)"
echo "Start a fresh session there. When done: ./scripts/openspec-ship.sh $id $mode"
