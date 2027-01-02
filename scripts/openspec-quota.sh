#!/usr/bin/env bash
# Show how much quota every agent has left, or pick the best one for a tier.
# Usage: scripts/openspec-quota.sh                         table of all agents
#        scripts/openspec-quota.sh pick <heavy|standard>   the agent, model and command to use
source "$(dirname "${BASH_SOURCE[0]}")/openspec-lib.sh"

fetch || echo "openspec: fetch failed; using the last fetched $BASE_REF" >&2
case "${1:-status}" in
    status) quota status "$BASE_REF" ;;
    pick)
        [[ "${2:-}" =~ ^(heavy|standard)$ ]] || die "usage: openspec-quota.sh pick <heavy|standard>" 2
        choice="$(quota pick "$2" "$BASE_REF")" || exit $?
        read -r agent model <<<"$choice"
        echo "$agent $model"
        echo "Start it with: $(quota launch "$2" "$agent" "$model")" ;;
    *) die "usage: openspec-quota.sh [pick <heavy|standard>]" 2 ;;
esac
