#!/usr/bin/env bash
# List the OpenSpec changes of a tier that nobody holds, and who should take them.
# Usage: scripts/openspec-next.sh <heavy|standard>
# OPENSPEC_REF=HEAD reads the current commit instead of origin/develop.
source "$(dirname "${BASH_SOURCE[0]}")/openspec-lib.sh"

[ $# -eq 1 ] || die "usage: openspec-next.sh <heavy|standard>" 2
fetch || echo "openspec: fetch failed; using the last fetched $BASE_REF" >&2
route next "${OPENSPEC_REF:-$BASE_REF}" "$1"
if choice="$(quota pick "$1" "${OPENSPEC_REF:-$BASE_REF}")"; then
    echo "Most quota left now: $choice (openspec-claim.sh <work> auto)"
fi
