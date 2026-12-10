#!/usr/bin/env bash
# Lists PRs whose head commit has no ci/local status, while the repo's CI_MODE is local
# (panyam/ci-actions#30). GitHub skips those PRs' jobs, so nothing tested them.
#
#   unchecked.sh [--state open] [--context ci/local] [owner/repo]
#
# --state is open (the default), merged or all. `--state merged` finds PRs that merged untested.
# It leaves out PRs that merged before CI_MODE last changed, since GitHub ran their jobs, and
# merged PRs whose merge commit has the status.
# With no repo it uses the current one. Each line is `#<number> <short sha> <title>`. A pass from
# the pre-push hook lands a few seconds after the push, so a PR pushed moments ago can show here.
#
# Exit codes: 0 nothing to list or CI_MODE isn't local, 1 it listed PRs, 2 bad arguments.
set -euo pipefail

state=open context=ci/local repo=""
while [ $# -gt 0 ]; do
  case "$1" in
    --state) state=$2; shift 2 ;;
    --context) context=$2; shift 2 ;;
    */*) repo=$1; shift ;;
    *) echo "usage: $0 [--state open|merged|all] [--context ci/local] [owner/repo]" >&2; exit 2 ;;
  esac
done
case "$state" in open | merged | all) ;; *) echo "unchecked: --state is open, merged or all, not $state" >&2; exit 2 ;; esac
[ -n "$repo" ] || repo=$(gh repo view --json nameWithOwner -q .nameWithOwner)

var=$(gh api "repos/$repo/actions/variables/CI_MODE" -q '"\(.value) \(.updated_at)"' 2>/dev/null) || var=github
mode=${var%% *} since=${var#* }
if [ "$mode" != local ]; then
  echo "unchecked: $repo's CI_MODE is $mode, so GitHub runs its jobs."
  exit 0
fi

# statusCheckRollup holds both check runs (.name) and commit statuses (.context), for the head
# commit only. A merged PR also counts as checked when its merge commit has the status, since a
# branch from before local-ci has no `make ci` to run on its head.
candidates=$(gh pr list -R "$repo" --state "$state" --limit 200 \
  --json number,headRefOid,title,mergedAt,mergeCommit,statusCheckRollup \
  -q ".[] | select((.mergedAt // \"9999\") >= \"$since\")
         | select([.statusCheckRollup[]? | .context // empty] | index(\"$context\") | not)
         | \"\(.mergeCommit.oid // \"-\") #\(.number) \(.headRefOid[0:7]) \(.title)\"")
list=""
while read -r merge line; do
  [ -n "$merge" ] || continue
  if [ "$merge" != - ]; then
    n=$(gh api "repos/$repo/commits/$merge/status" -q "[.statuses[] | select(.context == \"$context\")] | length" 2>/dev/null) || n=0
    [ "$n" = 0 ] || continue
  fi
  list+="$line"$'\n'
done <<<"$candidates"
list=${list%$'\n'}
if [ -z "$list" ]; then
  echo "unchecked: every $state PR in $repo has a $context status."
  exit 0
fi
echo "unchecked: these $state PRs in $repo have no $context status. Check each one out and run scripts/local-ci local-ci:"
echo "$list"
exit 1
