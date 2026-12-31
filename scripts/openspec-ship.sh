#!/usr/bin/env bash
# Verify claimed work and ship it.
# Usage: scripts/openspec-ship.sh <change-id>[/<task>] [solo|multi] [--force]
#   multi  push, open the PR, lock -> in_review; another model reviews and merges.
#   solo   self-audit, rebase, push, open the PR, wait for green CI, merge, clean up.
#          Refused while another agent has live work, unless --force.
# The mode defaults to the one in the lock. Once the PR is merged, run it again
# to delete the lock, the worktree and the branch. The workboard follows: a
# task's row goes when its PR opens, a change's row when it is merged.
source "$(dirname "${BASH_SOURCE[0]}")/openspec-lib.sh"

cleanup() { # the PR is merged
    fetch
    git -C "$ROOT" merge-base --is-ancestor "$branch" "$BASE_REF" \
        || die "$branch has commits that are not in $BASE; not cleaning up"
    [ -z "$(git -C "$wt" status --porcelain 2>/dev/null)" ] || die "$wt has uncommitted work; not cleaning up"
    update_lock delete delete "lock: release $work (merged)"
    cd "$MAIN_WT"
    if git show-ref --verify --quiet "refs/remotes/origin/$branch"; then
        git push --quiet origin --delete "$branch" || echo "openspec: could not delete origin/$branch" >&2
    fi
    # Last: this script may be running from the worktree it removes.
    [ ! -d "$wt" ] || git worktree remove "$wt"
    git branch --quiet -D "$branch"
    echo "Merged and cleaned up: $work"
}

main() {
    local mode="" force=0 a arg="" row title body pr="" state="" url others agent model outside f d ok
    for a in "$@"; do
        case "$a" in
            solo|multi) mode="$a" ;;
            --force) force=1 ;;
            -*) die "unknown option $a" 2 ;;
            *) [ -z "$arg" ] || die "unexpected argument $a" 2; arg="$a" ;;
        esac
    done
    [ -n "$arg" ] || die "usage: openspec-ship.sh <change-id>[/<task>] [solo|multi] [--force]" 2
    set_names "$arg"
    [ -d "$wt" ] || die "no worktree $wt; claim the change first"
    fetch
    require_own_lock
    agent="$(route field "$BASE_REF" "$work" owner_agent)"
    model="$(route field "$BASE_REF" "$work" model)"
    mode="${mode:-$(route field "$BASE_REF" "$work" mode)}"
    cd "$wt"
    [ "$(git branch --show-current)" = "$branch" ] || die "$wt is not on $branch"

    if command -v gh >/dev/null; then
        read -r pr state < <(gh pr list --head "$branch" --base "$BASE" --state all --limit 1 \
            --json number,state --jq '.[] | "\(.number) \(.state)"') || true
    fi
    # Without gh, work that was shipped and is now in develop was merged.
    if ! command -v gh >/dev/null && [ "$(route field "$BASE_REF" "$work" status)" = in_review ]; then
        state=MERGED
    fi
    if [ "$state" = "MERGED" ] && git merge-base --is-ancestor HEAD "$BASE_REF"; then
        cleanup
        return
    fi
    [ "$state" = "OPEN" ] || pr=""

    [ -z "$(git status --porcelain)" ] || die "uncommitted changes in $wt"
    [ "$(git rev-list --count "$BASE_REF..HEAD")" -gt 0 ] || die "$branch has no commits to ship"
    if [ "$mode" = "solo" ] && [ "$force" -eq 0 ]; then
        others="$(route others "$BASE_REF" "$agent" "$key")"
        [ -z "$others" ] || die "solo refused, other agents are working (use multi, or --force):
$others" 4
    fi

    "$wt/scripts/openspec-verify.sh" "$work"

    if [ "$mode" = "solo" ]; then
        echo "== self-audit: git diff $BASE_REF...HEAD"
        git diff --stat "$BASE_REF...HEAD" | tail -30
        git diff --check "$BASE_REF...HEAD" || die "whitespace errors or conflict markers in the diff"
        outside=""
        while IFS= read -r f; do
            ok=0
            while IFS= read -r d; do
                [[ "$f" == "${d%/}" || "$f" == "${d%/}/"* ]] && ok=1
            done < <(route directories "$BASE_REF" "$work"; echo openspec; echo docs)
            [ "$ok" -eq 1 ] || outside+="  $f"$'\n'
        done < <(git diff --name-only "$BASE_REF...HEAD")
        [ -z "$outside" ] || printf 'warning: outside the directories in proposal.md:\n%s' "$outside"
        git rebase --quiet "$BASE_REF" || { git rebase --abort; die "rebase onto $BASE_REF conflicts; resolve it by hand"; }
        # The fetch above moved origin/$branch, so the lease alone would let this
        # overwrite commits someone else pushed; --force-if-includes refuses.
        git push --quiet --force-with-lease --force-if-includes -u origin "$branch"
    else
        git push --quiet -u origin "$branch"
    fi

    title="$(route title HEAD "$work")"
    body="OpenSpec \`$work\`, by $agent ($model), mode $mode.

\`./scripts/openspec-verify.sh $work\` passed at $(git rev-parse --short HEAD).
Auditor (a different model family): $(route auditors "$model")."
    if ! command -v gh >/dev/null; then
        [ "$work" != "$key" ] && row=delete || row="in review"
        update_lock in_review "$row" "lock: $work in review ($agent)"
        echo "gh is not installed; $branch is pushed. Open the PR with:"
        printf '  gh pr create --base %s --head %s --title %q --body %q\n' "$BASE" "$branch" "$title" "$body"
        return
    fi
    if [ -z "$pr" ]; then
        url="$(gh pr create --base "$BASE" --head "$branch" --title "$title" --body "$body")"
        pr="${url##*/}"
    fi
    [ "$work" != "$key" ] && row=delete || row="PR #$pr in review"
    update_lock in_review "$row" "lock: $work in review, PR #$pr ($agent)"

    if [ "$mode" = "multi" ]; then
        echo "PR #$pr is open. Audit it with a different model family: $(route auditors "$model")"
        echo "After the merge, run this again to clean up."
        return
    fi
    echo "PR #$pr: waiting for CI"
    for a in $(seq 12); do # checks take a moment to appear
        [ "$(gh pr view "$pr" --json statusCheckRollup --jq '.statusCheckRollup | length')" = 0 ] || break
        [ "$a" -lt 12 ] || die "PR #$pr has no CI checks after 2 minutes; not merging"
        sleep 10
    done
    gh pr checks "$pr" --watch --fail-fast --interval 30 >/dev/null || die "CI failed on PR #$pr; not merged. See: gh pr checks $pr"
    gh pr merge "$pr" --merge --match-head-commit "$(git rev-parse HEAD)"
    cleanup
}

main "$@"
exit
