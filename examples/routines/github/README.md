# A routine that looks after GitHub pull requests and issues

An example of a routine (ADR-099): nothing in Shrooms Agents knows about
GitHub. A routine is a schedule, an optional check (a command run without the
model) and a prompt; the session is woken only when the check prints something
different from last time, and is sent the prompt with what it printed.

Here the check lists the PRs and issues a session looks after, and the prompt
tells it what to do about the ones that changed.

## Set it up

On the session's machine, with `gh` logged in and `jq` installed:

1. Copy `check.sh` somewhere the session can run it, and `watch.example`
   beside it as `watch.txt`; edit the list.
2. In the Agents app, open the session, **settings → routines → add**:
   - **title:** GitHub
   - **when:** daily at 08:00 (or every few hours)
   - **check:** `~/routines/github/check.sh ~/routines/github/watch.txt`
   - **prompt:** the text of `prompt.md`
3. Say in the session's **responsible for** what it may do alone (for
   example "push to my own PR branches, rebase them, answer review
   comments"); the prompt leaves everything else to you.

A caged session needs `gh`, `jq` and a token inside its cage; the check runs
there.

Run `./check.sh watch.txt` by hand first: what it prints is what the session
will be sent, and a line that changes on every run (a time, a counter) would
wake it every time.
