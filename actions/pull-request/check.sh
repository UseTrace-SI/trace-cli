#!/bin/sh
# Reports whether a pull request is ready to review: its required checks,
# policy, approval, open conversations and who wrote the lines. Run by
# actions/pull-request/action.yml. It reads the pull request's commits and
# never runs code from them.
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
case $repo in */*/*|/*|*/|*[!A-Za-z0-9._/-]*) note "invalid repository '$repo'"; exit 1 ;; */*) ;; *) note "invalid repository '$repo'"; exit 1 ;; esac

if [ "$(git rev-parse --is-shallow-repository)" = true ]; then
  git fetch --quiet --no-tags --unshallow "$remote"
fi
for c in "$base" "$head"; do
  git cat-file -e "$c^{commit}" 2>/dev/null || git fetch --quiet --no-tags "$remote" "$c" || git fetch --quiet --no-tags "$remote" "refs/pull/$number/head"
done
"$TRACE" notes fetch "$remote" >/dev/null || note "no Trace notes on $remote"

mkdir -p "$out"
report="$out/trace-report.md" sarif="$out/trace-policy.sarif" json="$out/trace-verify.json" evidence="$out/trace-github"
rm -rf "$evidence"
mkdir -p "$evidence"

# Save GitHub's answers. A failed request leaves no file, and the report then
# says the answer is missing instead of guessing.
save() {
  file=$1
  shift
  if gh api "$@" > "$evidence/$file.part" 2>/dev/null; then
    mv "$evidence/$file.part" "$evidence/$file"
  else
    rm -f "$evidence/$file.part"
    note "could not read $file"
  fi
}
# The head, and the few commits before it, to say where a check last passed.
for c in $(git rev-list --first-parent --max-count=5 "$base..$head"); do
  save "check-runs-$c.json" "repos/$repo/commits/$c/check-runs?filter=all&per_page=100" --paginate --slurp
  save "statuses-$c.json" "repos/$repo/commits/$c/statuses?per_page=100" --paginate --slurp
  save "workflow-runs-$c.json" "repos/$repo/actions/runs?head_sha=$c&per_page=100" --paginate --slurp
done
save reviews.json "repos/$repo/pulls/$number/reviews?per_page=100" --paginate --slurp
# shellcheck disable=SC2016 # GraphQL variables, not shell ones
save threads.json graphql --paginate --slurp -f owner="${repo%%/*}" -f name="${repo#*/}" -F number="$number" -f query='
  query($owner: String!, $name: String!, $number: Int!, $endCursor: String) {
    repository(owner: $owner, name: $name) { pullRequest(number: $number) {
      reviewThreads(first: 100, after: $endCursor) {
        pageInfo { hasNextPage endCursor }
        nodes { isResolved isOutdated path line }
      } } } }'

# `approved: auto` lets reviews decide; true and false are the workflow's own answer.
set --
case ${PR_APPROVED:-auto} in
  auto) ;;
  true) set -- --approved ;;
  *) echo '[]' > "$evidence/reviews.json" ;;
esac
if [ -n "${PR_SELF_CHECK:-}" ]; then set -- "$@" --self-check "$PR_SELF_CHECK"; fi
# Test reports count only for the commit they were made from: the merge of the
# pull request with its base, unless the workflow says otherwise.
if [ -n "${PR_TESTS:-}" ]; then
  tested=${PR_TESTS_COMMIT:-}
  if ! valid_sha "$tested"; then note "invalid commit '$tested' for the test reports"; exit 1; fi
  if git cat-file -e "$tested^{commit}" 2>/dev/null || git fetch --quiet --no-tags "$remote" "$tested"; then
    while IFS= read -r path; do
      if [ -n "$path" ]; then set -- "$@" --tests "$path"; fi
    done <<EOF
$PR_TESTS
EOF
    set -- "$@" --tests-commit "$tested"
  else
    note "commit $tested cannot be read, so its test reports are left out"
  fi
fi

code=0
"$TRACE" verify --rev "$base..$head" --github "$evidence" --save "$out" "$@" || code=$?
if [ "$code" -ne 0 ] && [ "$code" -ne 2 ]; then note "the verification failed to run"; exit 1; fi
readiness=$(jq -r .readiness "$json")
policy_status=$(jq -r 'if .policy_status == "none" then "skipped" else .policy_status end' "$json")

if [ -n "${GITHUB_OUTPUT:-}" ]; then
  {
    echo "report=$report"
    echo "json=$json"
    echo "readiness=$readiness"
    echo "policy=$policy_status"
    if [ "$policy_status" != skipped ]; then echo "sarif=$sarif"; fi
  } >> "$GITHUB_OUTPUT"
fi
# The job summary works for pull requests from forks too, whose token cannot comment.
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then cat "$report" >> "$GITHUB_STEP_SUMMARY"; fi

if [ "${PR_COMMENT:-true}" = true ]; then
  body="$out/trace-comment.md"
  { echo "$marker"; cat "$report"; } > "$body"
  jq -Rs '{body: .}' < "$body" > "$body.json"
  existing=$(gh api "repos/$repo/issues/$number/comments" --paginate \
    --jq "map(select(.user.login == \"github-actions[bot]\" and (.body | startswith(\"$marker\")))) | .[0].id // empty" | head -n 1)
  if [ -n "$existing" ]; then
    gh api --method PATCH "repos/$repo/issues/comments/$existing" --input "$body.json" >/dev/null ||
      echo "::warning::Could not update the pull request comment (a pull request from a fork has a read-only token). The report is in the job summary."
  else
    gh api --method POST "repos/$repo/issues/$number/comments" --input "$body.json" >/dev/null ||
      echo "::warning::Could not comment on the pull request (a pull request from a fork has a read-only token). The report is in the job summary."
  fi
fi

if [ "$policy_status" = failed ] && [ "${PR_FAIL_ON_POLICY:-true}" = true ]; then
  note "the pull request breaks .trace-policy"
  exit 1
fi
if [ "$readiness" != ready ] && [ "${PR_REQUIRE_VERIFIED:-false}" = true ]; then
  note "the pull request is not verified ($readiness)"
  exit 1
fi
