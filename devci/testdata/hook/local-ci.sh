#!/usr/bin/env bash
# Runs a repo's CI on this machine, and posts the result on the commit as a status, so a PR still
# shows a check when GitHub can't run jobs (panyam/ci-actions#24).
#
#   local-ci.sh [--target ci] [--sha <sha>] [--branch <name>] [--context ci/local] [--no-status]
#
# It runs `make <target>` (default `ci`) in the checkout it's called from. That checkout has to be
# at <sha> (default HEAD) with no uncommitted changes to tracked files, so the result is the
# commit's. It posts a pending status, then success or failure, with `gh api` on the repo's
# origin. When GitHub doesn't have the commit yet, as from a pre-push hook, it posts only a pass,
# in the background, once the push lands. --no-status, or LOCAL_CI_NO_STATUS=1, skips the statuses. The log goes to
# ${XDG_CACHE_HOME:-~/.cache}/local-ci/<owner_repo>/<sha>.log. make sees LOCAL_CI_ARTIFACTS, a folder
# for step logs and reports (#41): <sha>/ beside the log unless the caller set it. --branch names the commit's branch
# when the checkout is detached, as in the worktree `local-ci serve` runs in. The report, the PR
# comment and the default-branch check read it.
#
# When it posts a final status, it also writes a markdown report of the run (#33): the commit, the
# machine, the time, a table of the `ci: <step> pass|FAIL, <details>` lines make printed, and the
# log's last 50 lines on a failure. It leaves out the rest of the log, which can print secrets. It
# commits the report as <sha>.md to the repo's ci-reports branch, with no checkout, and the status
# links to it. README.md on that branch lists the newest LOCAL_CI_REPORTS_KEEP (default 100) runs,
# and older reports drop off. Each push replaces the branch with one commit, so it doesn't grow.
# LOCAL_CI_NO_REPORT=1 skips the report.
#
# When the branch has an open PR, it also puts the report in one comment on that PR, and edits
# the same comment on each later run, so the PR shows the latest step table without a click (#35).
# A merge commit has no PR, so it gets only the status link. LOCAL_CI_NO_COMMENT=1 skips it.
#
# After a pass with the default branch (origin/HEAD) checked out, it runs unchecked.sh, which
# lists open PRs with no ci/local status (#30). --no-status skips that too.
#
# Exit codes: 0 passed, 1 the target failed, 2 it couldn't start (bad arguments, a dirty tree, or
# the checkout isn't at <sha>).
set -euo pipefail
# shellcheck disable=SC2046
unset $(git rev-parse --local-env-vars)

target=ci sha="" branch="" context=ci/local status=1
[ "${LOCAL_CI_NO_STATUS:-}" = 1 ] && status=0
while [ $# -gt 0 ]; do
  case "$1" in
    --target) target=$2; shift 2 ;;
    --sha) sha=$2; shift 2 ;;
    --branch) branch=$2; shift 2 ;;
    --context) context=$2; shift 2 ;;
    --no-status) status=0; shift ;;
    *) echo "local-ci: unknown argument $1" >&2; exit 2 ;;
  esac
done

here=$(cd "$(dirname "$0")" && pwd)
root=$(git rev-parse --show-toplevel)
cd "$root"
head=$(git rev-parse HEAD)
sha=${sha:-$head}
if [ "$sha" != "$head" ]; then
  echo "local-ci: this checkout is at ${head:0:12}, not ${sha:0:12}. Check that commit out, then run it again." >&2
  exit 2
fi
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
  echo "local-ci: tracked files have uncommitted changes. Commit or stash them, so the run tests the commit." >&2
  exit 2
fi

# owner/repo from the origin URL, for the statuses and the log's folder.
url=$(git remote get-url origin 2>/dev/null || true)
repo=$(sed -E 's#^(https?://[^/]+/|git@[^:]+:|ssh://git@[^/]+/)##; s#\.git$##' <<<"$url")
[ -n "$repo" ] || repo=$(basename "$root")
log_dir="${XDG_CACHE_HOME:-$HOME/.cache}/local-ci/${repo//\//_}"
mkdir -p "$log_dir"
log="$log_dir/$sha.log"
# A folder for this run's step logs and reports, which make reads as LOCAL_CI_ARTIFACTS. A caller
# such as local-ci-serve can pass its own; otherwise it's <sha>/ beside the log, emptied first.
if [ -z "${LOCAL_CI_ARTIFACTS:-}" ]; then
  LOCAL_CI_ARTIFACTS="$log_dir/$sha"
  rm -rf "$LOCAL_CI_ARTIFACTS"
fi
mkdir -p "$LOCAL_CI_ARTIFACTS"
export LOCAL_CI_ARTIFACTS

report_url=""
post() { # post <state> <description>
  gh api -X POST "repos/$repo/statuses/$sha" -f state="$1" -f context="$context" -f description="$2" \
    ${report_url:+-f target_url="$report_url"} >/dev/null 2>&1
}

[ -n "$branch" ] || branch=$(git symbolic-ref -q --short HEAD 2>/dev/null || true)
reports=ci-reports
write_report() { # write_report <passed|failed> <took> <summary> <file>
  local icon=✅; [ "$1" = passed ] || icon=❌
  {
    echo "# $icon make $target $1 at ${sha:0:12}"
    echo
    echo "| | |"
    echo "|-|-|"
    echo "| Commit | [${sha:0:12}](https://github.com/$repo/commit/$sha) |"
    [ -z "$branch" ] || echo "| Branch | \`$branch\` |"
    echo "| Machine | $host |"
    echo "| Finished | $(date -u '+%Y-%m-%d %H:%M UTC') |"
    echo "| Took | ${2}s |"
    [ -z "$3" ] || echo "| Summary | ${3//|/\\|} |"
    local steps
    steps=$(sed -nE 's/\|/\\|/g; s/^ci: ([^ ,]+) (pass|PASS|fail|FAIL)[,:]? ?(.*)$/| \1 | \2 | \3 |/p' "$log")
    if [ -n "$steps" ]; then
      echo
      echo "## Steps"
      echo
      echo "| Step | Result | Details |"
      echo "|-|-|-|"
      echo "$steps"
    fi
    if [ "$1" = failed ]; then
      echo
      echo "## Last 50 lines of the log"
      echo
      echo "~~~~text"
      tail -50 "$log"
      echo "~~~~"
    fi
  } >"$4"
}

# publish_report <file> <passed|failed> <took> <summary>: commits <file> as <sha>.md to the
# ci-reports branch on origin, with the index in README.md. It builds the tree with git plumbing,
# so the checkout isn't touched. A push that loses a race with another machine fetches and retries.
publish_report() {
  local keep=${LOCAL_CI_REPORTS_KEEP:-100} ref=refs/local-ci/$reports
  local row
  row="| [${sha:0:12}]($sha.md) | $2 | \`${branch:-detached}\` | $host | $(date -u '+%Y-%m-%d %H:%M UTC') | ${3}s | ${4//|/\\|} |"
  local _ old blob rows kept index tree commit
  for _ in 1 2 3; do
    if git fetch -q origin "+refs/heads/$reports:$ref" 2>/dev/null; then old=$(git rev-parse "$ref"); else old=""; fi
    blob=$(git hash-object -w "$1")
    rows=$( { echo "$row"; [ -z "$old" ] || git show "$old:README.md" 2>/dev/null | grep '^| \[' | grep -vF "($sha.md)"; } | head -n "$keep")
    # shellcheck disable=SC2016 # the backticks are markdown
    index=$(printf '# local-ci reports\n\nThe newest %s runs of `make %s`, newest first.\n\n| Commit | Result | Branch | Machine | Finished | Took | Summary |\n|-|-|-|-|-|-|-|\n%s\n' "$keep" "$target" "$rows" | git hash-object -w --stdin)
    kept=$(sed -nE 's/^\| \[[^]]*\]\(([0-9a-f]+\.md)\).*/\1/p' <<<"$rows" | tr '\n' ' ')
    tree=$( {
      printf '100644 blob %s\tREADME.md\n' "$index"
      printf '100644 blob %s\t%s.md\n' "$blob" "$sha"
      [ -z "$old" ] || git ls-tree "$old" | awk -F'\t' -v keep="$kept" -v me="$sha.md" '
        BEGIN { n = split(keep, k, " "); for (i = 1; i <= n; i++) want[k[i]] = 1 }
        $2 != me && want[$2]'
    } | git mktree)
    commit=$(git commit-tree "$tree" -m "local-ci report for ${sha:0:12}")
    if git push -q --no-verify --force-with-lease="refs/heads/$reports:$old" origin "$commit:refs/heads/$reports" 2>/dev/null; then
      return 0
    fi
  done
  return 1
}
# sticky_comment <report file>: creates or edits the PR comment that starts with $marker.
marker="<!-- local-ci report -->"
sticky_comment() {
  [ -n "$branch" ] || return 0
  local pr id body
  pr=$(gh pr list -R "$repo" --head "$branch" --state open --json number -q '.[0].number // empty' 2>/dev/null) || return 0
  [ -n "$pr" ] || return 0
  body="$log_dir/$sha.comment.md"
  { echo "$marker"; cat "$1"; echo; echo "[Report on ci-reports]($report_url)"; } >"$body"
  id=$(gh api --paginate "repos/$repo/issues/$pr/comments?per_page=100" \
    -q ".[] | select(.body | startswith(\"$marker\")) | .id" 2>/dev/null | head -1) || id=""
  if [ -n "$id" ]; then
    gh api -X PATCH "repos/$repo/issues/comments/$id" -F body=@"$body" >/dev/null 2>&1
  else
    gh api -X POST "repos/$repo/issues/$pr/comments" -F body=@"$body" >/dev/null 2>&1
  fi || echo "local-ci: couldn't comment on PR #$pr" >&2
}

# From a pre-push hook the commit isn't on GitHub yet, and GitHub refuses a status on it. Then the
# pending status is skipped, and a pass is posted from the background once the push lands. A
# failure stops the push, so it posts nothing.
# A pending status posted late could land after the final one and replace it.
on_github=0
if [ "$status" = 1 ] && gh api "repos/$repo/commits/$sha" --silent >/dev/null 2>&1; then on_github=1; fi
report() { # report <state> <description>
  [ "$status" = 1 ] || return 0
  if [ "$on_github" = 1 ]; then
    post "$1" "$2" || echo "local-ci: couldn't post the $1 status to $repo (is gh logged in?)" >&2
    return 0
  fi
  # A failure stops the push, so that commit never arrives, and there's nothing to post on.
  [ "$1" = success ] || return 0
  echo "local-ci: posting the $1 status once ${sha:0:12} reaches $repo"
  (
    for _ in $(seq 1 60); do
      sleep 5
      post "$1" "$2" && exit 0
    done
    echo "$(date): gave up posting $1 to $repo at $sha" >>"$log_dir/status-errors.log"
  ) </dev/null >/dev/null 2>&1 &
  disown || true
}

host=$(hostname -s 2>/dev/null || hostname)
report pending "make $target running on $host"
echo "local-ci: make $target at ${sha:0:12} (log: $log)"
start=$SECONDS
set +e
make "$target" 2>&1 | tee "$log"
code=${PIPESTATUS[0]}
set -e
took=$((SECONDS - start))
# A `local-ci-summary: <text>` line from make, such as a test count, goes into the status, so a
# PR can compare it with the same line in GitHub's job summary.
summary=$(grep -E '^local-ci-summary: ' "$log" | tail -1 | sed 's/^local-ci-summary: //' || true)
suffix=${summary:+: $summary}
result=passed; [ "$code" = 0 ] || result=failed
# A failed push never reaches GitHub, so it gets no status, and no report to link from one.
if [ "$status" = 1 ] && [ "${LOCAL_CI_NO_REPORT:-}" != 1 ] && { [ "$code" = 0 ] || [ "$on_github" = 1 ]; }; then
  write_report "$result" "$took" "$summary" "$log_dir/$sha.md"
  if publish_report "$log_dir/$sha.md" "$result" "$took" "$summary"; then
    report_url="https://github.com/$repo/blob/$reports/$sha.md"
    echo "local-ci: report at $report_url"
    [ "${LOCAL_CI_NO_COMMENT:-}" = 1 ] || sticky_comment "$log_dir/$sha.md"
  else
    echo "local-ci: couldn't push the report to origin's $reports branch. It's at $log_dir/$sha.md" >&2
  fi
fi
if [ "$code" = 0 ]; then
  report success "$(cut -c1-140 <<<"make $target passed on $host in ${took}s$suffix")"
  echo "local-ci: make $target passed in ${took}s$suffix"
  default=$(git symbolic-ref -q --short refs/remotes/origin/HEAD 2>/dev/null || true)
  if [ "$status" = 1 ] && [ -n "$branch" ] && [ "origin/$branch" = "$default" ]; then
    "$here/unchecked.sh" --context "$context" "$repo" || true
  fi
else
  report failure "$(cut -c1-140 <<<"make $target failed on $host after ${took}s$suffix")"
  echo "local-ci: make $target failed after ${took}s. Log: $log" >&2
  exit 1
fi
