#!/usr/bin/env bash
# Turn on the tracked hooks in .githooks/ (docs/COLLABORATION.md §1a).
#
# core.hooksPath is relative to each worktree, and git silently runs no hooks
# where the directory is missing. So it is set for the whole clone only when
# every worktree has .githooks/. Until then, .git/hooks gets shims that run the
# tracked hook where there is one, and the older check-collab.sh where not.
#
# Safe to re-run. Does not overwrite hooks it did not install (marked with
# ATSAPBX_COLLAB_HOOK).

set -euo pipefail

cd "$(cd "$(dirname "$0")/.." && pwd)"

missing=""
while IFS= read -r wt; do
    [ ! -d "$wt" ] || [ -x "$wt/.githooks/pre-commit" ] || missing+="  $wt"$'\n'
done < <(git worktree list --porcelain | sed -n 's/^worktree //p')

if [ -z "$missing" ]; then
    git config core.hooksPath .githooks
    echo "core.hooksPath = .githooks (whole clone)"
    exit 0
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
while read -r _ local_sha remote_ref remote_sha; do
    case "${remote_ref:-}" in
        refs/heads/main) echo "FAIL: direct push to main is forbidden." >&2; exit 1 ;;
        refs/heads/develop)
            if git diff --name-only "$remote_sha" "$local_sha" \
                | grep -vE '^(docs/WORKBOARD\.md|openspec/locks/[^/]+)$' >&2; then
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
echo "core.hooksPath not set: these worktrees are on branches without .githooks/:"
printf '%s' "$missing"
echo "Run this again once they are gone or rebased."
