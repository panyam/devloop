#!/usr/bin/env bash
# Prints `local` when a repo's owner is out of Actions minutes this month, else `github`. The
# pre-push hook runs it in a repo whose CI_AUTO variable is 1 (panyam/ci-actions#34).
#
#   minutes.sh [--quiet] [owner/repo]
#
# It reads this month's usage from the owner's billing API, counting macOS minutes 10x and
# Windows minutes 2x, as GitHub does against the included minutes. The report lists public repos
# too, and their minutes are free, so it counts only the owner's private repos (#37). It answers `local` at 90% of
# the repo's CI_MINUTES_BUDGET variable, which defaults to 2000 (the Free plan's included minutes).
#
# The billing API needs the `user` scope on gh's token for a user, and returns 404 without it. It
# then prints a hint once and falls back to two weaker signals:
#   - CI_MODE is local and was set in this UTC month: still local. Set in an earlier month: github.
#   - Otherwise local only if the latest workflow run has the "spending limit" annotation.
#
# The answer is cached for 5 minutes in ${XDG_CACHE_HOME:-~/.cache}/local-ci/minutes-<owner_repo>,
# so a burst of pushes makes one billing call. Without --quiet it prints its reasoning on stderr.
# With no repo it uses the current one.
set -euo pipefail

quiet=0
[ "${1:-}" = --quiet ] && { quiet=1; shift; }
repo=${1:-}
[ -n "$repo" ] || repo=$(gh repo view --json nameWithOwner -q .nameWithOwner)
owner=${repo%%/*}

cache="${XDG_CACHE_HOME:-$HOME/.cache}/local-ci"
mkdir -p "$cache"
memo="$cache/minutes-${repo//\//_}"
say() { [ "$quiet" = 1 ] || echo "minutes: $*" >&2; }

if [ -n "$(find "$memo" -mmin -5 2>/dev/null)" ]; then
  say "cached answer from the last 5 minutes"
  cat "$memo"
  exit 0
fi
answer() { echo "$1" >"$memo"; echo "$1"; exit 0; }

vars=$(gh api "repos/$repo/actions/variables?per_page=100" -q '.variables[] | "\(.name)=\(.value)=\(.updated_at)"' 2>/dev/null) || vars=""
var() { sed -n "s/^$1=\([^=]*\)=.*/\1/p" <<<"$vars"; }
budget=$(var CI_MINUTES_BUDGET)
budget=${budget:-2000}
limit=$((budget * 9 / 10))

type_file="$cache/owner-type-$owner"
if [ ! -s "$type_file" ]; then
  t=$(gh api "users/$owner" -q .type 2>/dev/null) || t=User
  echo "$t" >"$type_file"
fi
case "$(cat "$type_file")" in Organization) billing=organizations ;; *) billing=users ;; esac

year=$(date -u +%Y)
month=$((10#$(date -u +%m)))
hint="$cache/billing-hint-shown"
if body=$(gh api "$billing/$owner/settings/billing/usage?year=$year&month=$month" 2>/dev/null) &&
  private=$(gh repo list "$owner" --visibility private --limit 1000 --json name -q '.[].name' 2>/dev/null); then
  rm -f "$hint"
  used=$(jq --arg private "$private" '($private | split("\n")) as $p | [.usageItems[]?
      | select((.product | ascii_downcase) == "actions" and (.unitType | ascii_downcase) == "minutes")
      | select(.repositoryName as $r | $p | index($r))
      | .quantity * (if (.sku | ascii_downcase | test("macos")) then 10
                     elif (.sku | ascii_downcase | test("windows")) then 2 else 1 end)]
    | add // 0 | floor' <<<"$body")
  if [ "$used" -ge "$limit" ]; then
    say "$owner used $used of $budget Actions minutes in $year-$month, at or past 90% ($limit): local"
    answer local
  fi
  say "$owner used $used of $budget Actions minutes in $year-$month, under 90% ($limit): github"
  answer github
fi

if grep -q '404' <<<"${body:-}" && [ ! -e "$hint" ]; then
  echo "local-ci: can't read $owner's Actions usage. Run \`gh auth refresh -h github.com -s user\` so auto mode sees it before a job fails. Until then it watches for jobs that weren't started." >&2
  touch "$hint"
fi

mode=$(var CI_MODE)
if [ "$mode" = local ]; then
  since=$(sed -n 's/^CI_MODE=[^=]*=\(.......\).*/\1/p' <<<"$vars")
  if [ "$since" = "$(date -u +%Y-%m)" ]; then
    say "no billing access; CI_MODE went local this month ($since): local"
    answer local
  fi
  say "no billing access; CI_MODE went local in $since, and minutes reset on the 1st: github"
  answer github
fi

run=$(gh api "repos/$repo/actions/runs?per_page=1" -q '.workflow_runs[0].id // empty' 2>/dev/null) || run=""
if [ -n "$run" ]; then
  jobs=$(gh api "repos/$repo/actions/runs/$run/jobs" -q '.jobs[].check_run_url' 2>/dev/null) || jobs=""
  for url in $jobs; do
    notes=$(gh api "repos/$repo/check-runs/${url##*/}/annotations" -q '.[].message' 2>/dev/null) || notes=""
    if grep -qi 'spending limit' <<<"$notes"; then
      say "no billing access; run $run has a job that wasn't started for the spending limit: local"
      answer local
    fi
  done
fi
say "no billing access, and the latest run shows no spending-limit failure: github"
answer github
