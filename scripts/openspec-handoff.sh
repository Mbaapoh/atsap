#!/usr/bin/env bash
# Hand claimed work to another agent, for example when your quota runs out.
# The lock, the worktree and the branch stay; only the owner and model change.
# Usage: scripts/openspec-handoff.sh <work> auto
#        scripts/openspec-handoff.sh <work> <agent-name> <model-name>
source "$(dirname "${BASH_SOURCE[0]}")/openspec-lib.sh"

[ $# -eq 3 ] || { [ $# -eq 2 ] && [ "$2" = auto ]; } || die "usage: openspec-handoff.sh <work> auto | <agent-name> <model-name>" 2
set_names "$1"
[ -d "$wt" ] || die "no worktree $wt; only its holder can hand it over"
fetch
require_own_lock
tier="$(route tier "$BASE_REF" "$work")"
from="$(route field "$BASE_REF" "$work" owner_agent)"
if [ "$2" = auto ]; then
    choice="$(quota pick "$tier" "$BASE_REF" "$from" "$(route field "$BASE_REF" "$work" model)")" || exit $?
    read -r agent model <<<"$choice"
else
    agent="$2" model="$3"
    route check "$tier" "$agent" "$model"
fi

for try in 1 2 3 4 5; do
    fetch
    require_own_lock
    at="$(git -C "$ROOT" rev-parse "$BASE_REF")"
    json="$(route handoff "$at" "$work" "$agent" "$model")"
    board="$(route board "$at" "$json" "in progress ($model, handed over by $from)")"
    if push_lock "$key" "$json" "$board" "lock: hand $work from $from to $agent ($model)" "$at"; then
        echo "$work now belongs to $agent ($model). In $wt, start:"
        echo "  $(quota launch "$tier" "$agent" "$model")"
        echo "First prompt:"
        echo "  Continue $work, handed over by $from. Read AGENTS.md and openspec/changes/${work%%/*}/, then"
        echo "  git log --oneline $BASE_REF..HEAD, git status and git diff to see what is done."
        exit 0
    fi
    sleep "$try"
done
die "could not hand over $work"
