#!/usr/bin/env bash
# A routine's check (ADR-099): one line per pull request or issue being
# watched, saying when it last changed and where it stands. The agent wakes
# the session only when this output differs from the last run's, so it prints
# nothing that changes on its own (no "now", no relative times).
#
# Usage: check.sh WATCHFILE   (see watch.example; needs gh, logged in)
set -u
watch=${1:?usage: check.sh WATCHFILE}

pr_line() { # repo, then gh pr list/view JSON objects on stdin
    jq -r --arg repo "$1" '
      "PR \($repo)#\(.number) \(.title) | updated \(.updatedAt)"
      + " | review \(if (.reviewDecision // "") == "" then "none" else .reviewDecision end)"
      # Only whether it conflicts: GitHub computes "mergeable" lazily, and its
      # UNKNOWN turning into MERGEABLE between two runs would wake the session
      # for nothing.
      + " | \(if .mergeable == "CONFLICTING" then "conflicts: needs a rebase" else "no conflicts" end) | CI \(
          [.statusCheckRollup[]? | (.conclusion // .state // "PENDING")]
          | if length == 0 then "none"
            elif any(. == "FAILURE" or . == "ERROR" or . == "TIMED_OUT" or . == "CANCELLED") then "failing"
            elif any(. == "PENDING" or . == "" or . == "IN_PROGRESS" or . == "QUEUED") then "running"
            else "passing" end)"'
}
issue_line() {
    jq -r --arg repo "$1" '"ISSUE \($repo)#\(.number) \(.title) | updated \(.updatedAt) | comments \(.comments | length)"'
}
PRF=number,title,updatedAt,reviewDecision,mergeable,statusCheckRollup
ISF=number,title,updatedAt,comments

while read -r kind what _; do
    case "$kind" in
        ""|\#*) continue ;;
        repo)  # mine there: PRs I opened, reviews asked of me, issues given to me
            gh pr list --repo "$what" --author @me --state open --json $PRF --jq '.[]' | pr_line "$what"
            gh pr list --repo "$what" --search "review-requested:@me" --state open --json $PRF --jq '.[]' | pr_line "$what"
            gh issue list --repo "$what" --assignee @me --state open --json $ISF --jq '.[]' | issue_line "$what" ;;
        pr)    # one I follow: OWNER/REPO#N
            gh pr view "${what#*#}" --repo "${what%#*}" --json $PRF,state --jq 'select(.state == "OPEN")' | pr_line "${what%#*}" ;;
        issue)
            gh issue view "${what#*#}" --repo "${what%#*}" --json $ISF,state --jq 'select(.state == "OPEN")' | issue_line "${what%#*}" ;;
        *) echo "watch file: unknown line kind '$kind'" ;;
    esac
done < "$watch" | sort -u
