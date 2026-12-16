#!/bin/sh
# Reports a pull request's attribution and checks its policy. Run by
# actions/pull-request/action.yml on pull_request events.
set -eu

TRACE=${TRACE:-trace}
base=${PR_BASE:?PR_BASE is the pull request base commit}
head=${PR_HEAD:?PR_HEAD is the pull request head commit}
number=${PR_NUMBER:?PR_NUMBER is the pull request number}
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}
remote=${PR_REMOTE:-origin}
out=${PR_OUTPUT_DIR:-${RUNNER_TEMP:-.}}
marker='<!-- trace-pull-request-report -->'

note() { printf 'trace pull request: %s\n' "$*"; }
valid_sha() { printf '%s' "$1" | grep -Eqx '[0-9a-f]{40}|[0-9a-f]{64}'; }
if ! valid_sha "$base" || ! valid_sha "$head"; then note "invalid base or head commit"; exit 1; fi
case $number in *[!0-9]*|'') note "invalid pull request number '$number'"; exit 1 ;; esac

if [ "$(git rev-parse --is-shallow-repository)" = true ]; then
  git fetch --quiet --no-tags --unshallow "$remote"
fi
for c in "$base" "$head"; do
  git cat-file -e "$c^{commit}" 2>/dev/null || git fetch --quiet --no-tags "$remote" "$c" || git fetch --quiet --no-tags "$remote" "refs/pull/$number/head"
done
"$TRACE" notes fetch "$remote" >/dev/null || note "no Trace notes on $remote"

mkdir -p "$out"
report="$out/trace-report.md" sarif="$out/trace-policy.sarif" summary="$out/trace-policy.txt"
"$TRACE" report --rev "$base..$head" --trust-rev "$base" --format markdown > "$report"

policy_status=skipped
if git cat-file -e "$base:.trace-policy" 2>/dev/null; then
  set -- policy check --rev "$base..$head"
  if [ "${PR_APPROVED:-auto}" = auto ]; then
    # Evaluate each reviewer's latest deciding state across all paginated
    # review pages: require zero active CHANGES_REQUESTED and at least one
    # active APPROVED review targeting the current pull request head commit.
    reviews=$(gh api "repos/$repo/pulls/$number/reviews" --paginate --slurp)
    approved=$(printf '%s' "$reviews" | jq -r --arg head "$head" '
      (if (type == "array" and length > 0 and (.[0] | type) == "array") then flatten(1) else . end)
      | map(select(.state == "APPROVED" or .state == "CHANGES_REQUESTED" or .state == "DISMISSED"))
      | group_by(.user.id // .user.login // "")
      | map(sort_by(.id // 0) | last)
      | ((any(.[]; .state == "CHANGES_REQUESTED") | not)
         and any(.[]; .state == "APPROVED" and (.commit_id == $head)))
    ')
    [ "$approved" = true ] && set -- "$@" --approved
  elif [ "${PR_APPROVED:-}" = true ]; then
    set -- "$@" --approved
  fi
  code=0
  "$TRACE" "$@" > "$summary" || code=$?
  if [ "$code" -gt 2 ] || [ "$code" -eq 1 ]; then
    cat "$summary"; note "the policy check failed to run"; exit 1
  fi
  "$TRACE" "$@" --format sarif > "$sarif" || [ $? -eq 2 ]
  policy_status=passed
  [ "$code" -eq 2 ] && policy_status=failed
  cat "$summary"
else
  note "no .trace-policy at the base; the policy check is skipped"
fi
[ -n "${GITHUB_OUTPUT:-}" ] && {
  echo "report=$report"
  echo "policy=$policy_status"
  [ "$policy_status" = skipped ] || echo "sarif=$sarif"
} >> "$GITHUB_OUTPUT"

if [ "${PR_COMMENT:-true}" = true ]; then
  body="$out/trace-comment.md"
  {
    echo "$marker"
    cat "$report"
    if [ "$policy_status" != skipped ]; then
      echo
      echo "**Policy:** $policy_status"
      echo
      echo '```text'
      sed 's/```/'"'''"'/g' "$summary"
      echo '```'
    fi
  } > "$body"
  jq -Rs '{body: .}' < "$body" > "$body.json"
  existing=$(gh api "repos/$repo/issues/$number/comments" --paginate \
    --jq "map(select(.user.login == \"github-actions[bot]\" and (.body | startswith(\"$marker\")))) | .[0].id // empty" | head -n 1)
  if [ -n "$existing" ]; then
    gh api --method PATCH "repos/$repo/issues/comments/$existing" --input "$body.json" >/dev/null ||
      echo "::warning::Could not update the pull request comment (a pull request from a fork has a read-only token)."
  else
    gh api --method POST "repos/$repo/issues/$number/comments" --input "$body.json" >/dev/null ||
      echo "::warning::Could not comment on the pull request (a pull request from a fork has a read-only token)."
  fi
fi

if [ "$policy_status" = failed ] && [ "${PR_FAIL_ON_POLICY:-true}" = true ]; then
  note "the pull request breaks .trace-policy"
  exit 1
fi
