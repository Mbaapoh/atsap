#!/usr/bin/env bash
# Turn on the tracked hooks in .githooks/ (docs/COLLABORATION.md §1a).
#
# .git/hooks gets shims that run the tracked hook of the worktree's branch, or
# the older checks on a branch from before .githooks/. core.hooksPath is not
# used: git silently runs no hooks in a worktree where that directory is missing.
#
# Safe to re-run. Does not overwrite hooks it did not install (marked with
# ATSAPBX_COLLAB_HOOK).

set -euo pipefail

cd "$(cd "$(dirname "$0")/.." && pwd)"

if [ "$(git config --local core.hooksPath || true)" = .githooks ]; then
    git config --local --unset core.hooksPath
    echo "Unset core.hooksPath"
fi

hooks_dir="$(git rev-parse --path-format=absolute --git-common-dir)/hooks"
mkdir -p "$hooks_dir"
for name in pre-commit pre-push; do
    target="$hooks_dir/$name"
    if [ -f "$target" ] && ! grep -q ATSAPBX_COLLAB_HOOK "$target"; then
        echo "SKIP: $target exists and is not managed by install-hooks.sh" >&2
        continue
    fi
    # Replace by rename: a commit in another worktree may be reading the old one.
    cat > "$target.new" <<'SHIM'
#!/usr/bin/env bash
# ATSAPBX_COLLAB_HOOK
set -euo pipefail
name="$(basename "$0")"
root="$(git rev-parse --show-toplevel)"
[ ! -x "$root/.githooks/$name" ] || exec "$root/.githooks/$name" "$@"
# A branch from before .githooks/.
if [ "$name" = pre-commit ]; then
    [ ! -x "$root/scripts/check-collab.sh" ] || exec "$root/scripts/check-collab.sh" --pre-commit
    exit 0
fi
zero=0000000000000000000000000000000000000000
while read -r _ local_sha remote_ref remote_sha; do
    case "${remote_ref:-}" in
        refs/heads/main) echo "FAIL: direct push to main is forbidden." >&2; exit 1 ;;
        refs/heads/develop)
            [ "$local_sha" != "$zero" ] || { echo "FAIL: deleting develop is forbidden." >&2; exit 1; }
            git merge-base --is-ancestor "$remote_sha" "$local_sha" 2>/dev/null \
                || { echo "FAIL: not a fast-forward of the remote develop; fetch and try again." >&2; exit 1; }
            changed="$(git diff --name-only "$remote_sha" "$local_sha")" || exit 1
            if grep -vE '^(docs/WORKBOARD\.md|openspec/locks/[^/]+|)$' <<<"$changed" >&2; then
                echo "FAIL: develop takes only docs/WORKBOARD.md and openspec/locks/ directly." >&2
                exit 1
            fi ;;
    esac
done
SHIM
    chmod +x "$target.new"
    mv "$target.new" "$target"
    echo "Installed $target"
done
