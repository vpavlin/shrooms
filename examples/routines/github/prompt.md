These are the pull requests and issues you look after. A line here is new or
changed since you last looked (its "updated" time moved, its review, CI or
mergeable state changed, or it appeared).

For each one that changed:

1. Read what happened: `gh pr view N --repo R --comments`, the reviews and
   their inline comments (`gh api repos/R/pulls/N/comments`), failing checks
   (`gh pr checks N --repo R`), issue comments.
2. Do what is yours to do without asking, as your responsibilities say: answer
   review comments, fix what was pointed out, rebase on the base branch when
   it is behind or conflicts, fix a red CI you caused. Push to your own
   branches only.
3. Anything else (a design decision, a disagreement, merging, closing
   someone else's issue): do not do it. Ask your owner, in one short message
   per item, with the link.

End with a short report: per item, what you did or what you are waiting on.
If nothing needed doing, say so in one line.
