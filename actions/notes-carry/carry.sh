#!/bin/sh
# Carries Trace notes onto the commits a pull request merge pushed to a
# branch. actions/notes-carry/action.yml runs it on a push event; the push's
# before..after range is exactly the commits the merge created.
set -eu

TRACE=${TRACE:-trace}
before=${CARRY_BEFORE:?CARRY_BEFORE is the push event before commit}
after=${CARRY_AFTER:?CARRY_AFTER is the push event after commit}
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}
remote=${CARRY_REMOTE:-origin}

note() { printf 'trace notes carry: %s\n' "$*"; }
valid_sha() { printf '%s' "$1" | grep -Eqx '[0-9a-f]{40}|[0-9a-f]{64}'; }

valid_sha "$after" || { note "invalid after commit '$after'"; exit 1; }
if ! valid_sha "$before" || ! printf '%s' "$before" | grep -q '[1-9a-f]'; then
  note "the push created the branch; nothing to carry"
  exit 0
fi
if [ "${GITHUB_EVENT_NAME:-push}" != push ]; then
  note "run this action on push events (got ${GITHUB_EVENT_NAME})"
  exit 1
fi
# An empty input still sets the variable; Trace rejects an empty key.
if [ -z "${TRACE_NOTES_SIGNING_KEY:-}" ]; then
  unset TRACE_NOTES_SIGNING_KEY
  echo "::warning::No signing-key input: carried notes are signed by a key made for this run, so reviewers see them as unverified. See the action's README."
fi
# Writing and merging notes makes commits on the notes ref.
export GIT_COMMITTER_NAME="${GIT_COMMITTER_NAME:-github-actions[bot]}"
export GIT_COMMITTER_EMAIL="${GIT_COMMITTER_EMAIL:-41898282+github-actions[bot]@users.noreply.github.com}"
export GIT_AUTHOR_NAME="${GIT_AUTHOR_NAME:-$GIT_COMMITTER_NAME}" GIT_AUTHOR_EMAIL="${GIT_AUTHOR_EMAIL:-$GIT_COMMITTER_EMAIL}"

if [ "$(git rev-parse --is-shallow-repository)" = true ]; then
  git fetch --quiet --no-tags --unshallow "$remote"
fi
git cat-file -e "$before^{commit}" 2>/dev/null || git fetch --quiet --no-tags "$remote" "$before"

"$TRACE" notes fetch "$remote"

# Walk the pushed commits oldest first. A commit that a pull request's merge
# produced (its merge_commit_sha) closes that pull request's range: the
# commits since the previous such commit, which is one squash commit or the
# commits of a rebase merge. Commits after the last one were pushed directly.
count=$(git rev-list --count --first-parent "$before..$after")
if [ "$count" -gt 200 ]; then
  note "the push has $count commits (more than 200); run trace notes carry by hand for its pull requests"
  exit 0
fi
start=$before carried=0
for commit in $(git rev-list --reverse --first-parent "$before..$after"); do
  pr=$(gh api "repos/$repo/commits/$commit/pulls" \
    --jq "map(select(.merge_commit_sha == \"$commit\" and .merged_at != null)) | first | select(. != null) | \"\(.number) \(.head.sha)\"")
  [ -n "$pr" ] || continue
  number=${pr%% *} head=${pr#* }
  case $number in *[!0-9]*|'') note "unexpected pull request number '$number'"; exit 1 ;; esac
  valid_sha "$head" || { note "unexpected pull request head '$head'"; exit 1; }
  note "pull request #$number (head $head): $start..$commit"
  git cat-file -e "$head^{commit}" 2>/dev/null || git fetch --quiet --no-tags "$remote" "refs/pull/$number/head"
  git cat-file -e "$head^{commit}" || { note "cannot fetch the pull request head $head"; exit 1; }
  set -- notes carry --from "$head" --to "$start..$commit"
  [ "${CARRY_INCLUDE_UNVERIFIED:-false}" = true ] && set -- "$@" --include-unverified
  "$TRACE" "$@"
  start=$commit carried=$((carried + 1))
done
if [ "$carried" -eq 0 ]; then
  note "no commit in $before..$after was pushed by a pull request merge; nothing to carry"
  exit 0
fi
"$TRACE" notes push "$remote"
