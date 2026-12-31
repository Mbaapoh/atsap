#!/usr/bin/env bash
# Claim work: check the tier, push the lock and its docs/WORKBOARD.md row in one
# commit, create the worktree.
# Usage: scripts/openspec-claim.sh <work> <agent-name> <model-name> [solo|multi] [options]
#        scripts/openspec-claim.sh <work> auto [solo|multi] [options]   picks by quota left
#        scripts/openspec-claim.sh <work> <agent-name> --heartbeat
# <work> is a change nobody holds (pbx-parking), or one task of a change that
# is already claimed on the workboard (pbx-voicemail/2.7).
#   --force             override the tier and quota guardrails (never another agent's lock)
#   --arranged          the change's owner agreed to hand you this task
#   --migrations "NNNN" reserve migration numbers (whole change only)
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
auto=0
[ "${args[1]:-}" != auto ] || [ "$heartbeat" -eq 1 ] || auto=1
[ "${#args[@]}" -eq $((3 - heartbeat - auto)) ] || die "usage: openspec-claim.sh <change-id>[/<task>] <agent-name> <model-name> | auto [solo|multi] [--force]" 2
agent="${args[1]}" model="${args[2]:-}"
set_names "${args[0]}"
if [ "$work" != "$key" ] && [ "$migrations$proto" != nonenone ]; then
    die "--migrations and --proto belong to the whole change; add them to its row in docs/WORKBOARD.md" 2
fi

fetch

if [ "$heartbeat" -eq 1 ]; then
    owner="$(route field "$BASE_REF" "$work" owner_agent)"
    [ "$owner" = "$agent" ] || die "$work is locked by $owner, not $agent" 4
    [ ! -d "$wt" ] || require_own_lock
    status="$(route field "$BASE_REF" "$work" status)"
    update_lock "$status" keep "lock: heartbeat $work ($agent)"
    echo "Heartbeat refreshed: $work"
    quota low "$agent" "$(route field "$BASE_REF" "$work" model)" \
        || echo "Finish up, or run: ./scripts/openspec-handoff.sh $work auto"
    exit 0
fi

# Everything below reads this one commit, even if another agent fetches.
before="$(git -C "$ROOT" rev-parse "$BASE_REF")"
tier="$(route tier "$before" "$work")"
note=""
if [ "$auto" -eq 1 ]; then
    choice="$(quota pick "$tier" "$before")" || exit $?
    read -r agent model <<<"$choice"
    echo "Picked $agent ($model): most quota left for $tier work"
fi
if [ "$force" -eq 1 ]; then
    route check "$tier" "$agent" "$model" 2>/dev/null || note=", tier check forced"
    quota check "$before" "$agent" "$model" || note+=", quota check forced"
else
    route check "$tier" "$agent" "$model"
    [ "$auto" -eq 1 ] || quota check "$before" "$agent" "$model"
fi
route available "$before" "$work" "$agent" "$arranged"
[ ! -e "$wt" ] || die "$wt already exists; nothing was claimed. Look at it before removing it."

json="$(route lock "$work" "$tier" "$agent" "$model" "$mode")"
board="$(route board "$before" "$json" "in progress ($model, $mode)" "$migrations" "$proto")"
push_lock "$key" "$json" "$board" "lock: $work ($agent, $model, $tier, $mode$note)" "$before" \
    || die "lock push rejected; nothing was changed locally. If another agent pushed first, run openspec-next.sh and pick again. If a hook refused it, run 'make install-hooks'." 5

# Puts the lock and the row back as they were: gone, or a stale owner's.
undo() {
    local old try at
    echo "openspec: could not create the worktree; undoing the claim" >&2
    old="$(git -C "$ROOT" show "$before:openspec/locks/$key.lock.json" 2>/dev/null || true)"
    for try in 1 2 3 4 5; do
        fetch
        at="$(git -C "$ROOT" rev-parse "$BASE_REF")"
        board="$(route restore "$at" "$json" "$before")"
        ! push_lock "$key" "$old" "$board" "lock: undo $work ($agent, claim failed)" "$at" || exit 1
        sleep "$try"
    done
    die "could not undo the claim of $work on $BASE"
}
# A worktree removed with rm -rf is still registered. Only this one is dropped.
if grep -qxF "worktree $wt" <<<"$(git -C "$ROOT" worktree list --porcelain)"; then
    git -C "$ROOT" worktree remove "$wt" || undo
fi
# A takeover continues the branch that is already there.
if git -C "$ROOT" show-ref --verify --quiet "refs/heads/$branch"; then
    git -C "$ROOT" worktree add --quiet "$wt" "$branch" || undo
elif git -C "$ROOT" show-ref --verify --quiet "refs/remotes/origin/$branch"; then
    git -C "$ROOT" worktree add --quiet -b "$branch" "$wt" "origin/$branch" || undo
else
    git -C "$ROOT" worktree add --quiet --no-track -b "$branch" "$wt" "$BASE_REF" || undo
fi

route field "$BASE_REF" "$work" claimed_at > "$(claim_file)"

# Without the hooks of install-hooks.sh, turn on the tracked ones for this
# worktree only.
if ! grep -qs ATSAPBX_COLLAB_HOOK "$(git -C "$ROOT" rev-parse --path-format=absolute --git-common-dir)/hooks/pre-push" \
    && [ -d "$wt/.githooks" ] && [ "$(git -C "$wt" config core.hooksPath || true)" != ".githooks" ]; then
    git -C "$ROOT" config extensions.worktreeConfig true
    git -C "$wt" config --worktree core.hooksPath .githooks
fi

echo "Claimed $work ($tier, $mode) for $agent ($model)"
echo "Worktree: $wt (branch $branch)"
start="$(quota launch "$tier" "$agent" "$model")"
echo "Start a fresh session there${start:+ with: $start}"
echo "When done: ./scripts/openspec-ship.sh $work $mode"
