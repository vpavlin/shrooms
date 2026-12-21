#!/usr/bin/env bash
# Load the Basecamp view offscreen and assert it read a fixture.
#
# There is no display here and Basecamp cannot be driven headlessly, but the
# QML runtime can: this catches the failures that matter — a view that does not
# load, and one that loads but understands nothing.
#
#   make basecamp-check                    # uses the checked-in fixture
#   FIXTURE=/run/shrooms/status.json make basecamp-check
set -euo pipefail
cd "$(dirname "$0")/../.."

FIXTURE=${FIXTURE:-basecamp/test/status.json}
# Where the qml runtime lives depends on how Qt was installed, and this script
# runs in two places that answer differently: a nix shell here, and a
# distribution package in CI. Looking only in the nix store made the check pass
# locally and fail in CI with a message nobody reads as "Qt is somewhere else".
if [ -z "${QML:-}" ]; then
    # Every layout this has actually been run under. Debian and Ubuntu put the
    # binary under a multiarch directory rather than /usr/lib/qt6, which is why
    # the first attempt at this still failed in CI with "no qml runtime found"
    # on a machine that had just installed one.
    for candidate in \
        $(command -v qml6 2>/dev/null) \
        $(command -v qml 2>/dev/null) \
        /usr/lib/qt6/bin/qml \
        $(ls -d /usr/lib/*/qt6/bin/qml 2>/dev/null | head -1) \
        $(ls -d /usr/lib/qt6/libexec/qml 2>/dev/null | head -1) \
        $(ls -d /nix/store/*-qtdeclarative-*/bin/qml 2>/dev/null | sort -V | tail -1) \
        $(find /usr/lib /usr/lib64 /usr/libexec /usr/local/lib -maxdepth 4 \
              \( -name qml -o -name qml6 \) -type f -perm -u+x 2>/dev/null | head -1) \
        $(dpkg -L qt6-declarative-dev-tools 2>/dev/null | grep -E '/(qml|qml6)$$' | head -1)
    do
        [ -x "$candidate" ] || continue
        QML=$candidate
        break
    done
fi
if [ -z "${QML:-}" ] || [ ! -x "$QML" ]; then
    echo "no qml runtime found; set QML=/path/to/qml" >&2
    # What was actually there, because "not found" on a machine that just
    # installed Qt is a packaging question and the answer is a directory
    # listing.
    # The last candidate is a bounded find over the usual prefixes, so
    # reaching here means Qt's qml runtime is genuinely not installed rather
    # than installed somewhere this script has not heard of — which is what
    # every previous version of this message meant and did not say.
    echo "looked in: PATH, /usr/lib/qt6/bin, /usr/lib/*/qt6/bin, /nix/store," >&2
    echo "and a find under /usr/lib, /usr/lib64, /usr/libexec, /usr/local/lib" >&2
    ls -d /usr/lib/*/qt6/bin /usr/lib/qt6/* 2>/dev/null >&2 || true
    echo "files from qt6-declarative-dev-tools:" >&2
    dpkg -L qt6-declarative-dev-tools 2>/dev/null | grep -iE "bin|libexec" | head -20 >&2 || \
        echo "  (package not installed)" >&2
    exit 1
fi
echo "==> qml runtime: $QML"

# The module path sits beside the binary, but the layout differs between a nix
# store path and a distribution one, so take whichever exists.
QMLDIR=$(dirname "$(dirname "$QML")")/lib/qt-6/qml
[ -d "$QMLDIR" ] || QMLDIR=$(dirname "$(dirname "$QML")")/qml
[ -d "$QMLDIR" ] || QMLDIR=$(ls -d /usr/lib/*/qt6/qml 2>/dev/null | head -1)
[ -d "$QMLDIR" ] || QMLDIR=$(dirname "$(dirname "$QML")")/lib/qt6/qml
echo "==> qml modules: $QMLDIR"

# The fake endpoint is torn down by the same trap as the workdir, not on the
# success path. It used to be killed after the last assertion, so any earlier
# failure leaked the server — and because the port is baked into the view, the
# next run then talked to a leftover server holding a deleted directory, got a
# 404, and failed with "status is not readable JSON". One failure poisoned every
# run after it, which is a miserable thing to debug.
srv=""
work=$(mktemp -d)
cleanup() {
    [ -n "$srv" ] && kill "$srv" 2>/dev/null
    rm -rf "$work"
}
trap cleanup EXIT
cp basecamp/Main.qml basecamp/test/Harness.qml "$work/"
cp "$FIXTURE" "$work/status.json"

run() {
    # `|| true`, because a non-zero exit here is information rather than the
    # end of the run: the whole point of the assertions below is to say what
    # the view did or did not do, and set -e would abort before any of them
    # printed. A missing QML module reported itself as "make: Error 2" and not
    # one word more.
    # In one timezone wherever it runs: the fixtures' times are written in
    # +02:00 and the checks read them as a clock shows them, so on CI's UTC
    # "runs out 13:40" read 11:40 and failed (2026-10-08). A POSIX rule, not
    # a zone name: nix's Qt finds no zone database and falls back to UTC.
    # And bounded: a harness that stops before quitting (a timer chain broken
    # by a slow runner) held a CI job for its full six hours on 2026-12-09,
    # instead of failing on the checks below within minutes.
    TZ='CET-1CEST,M3.5.0,M10.5.0/3' QT_QPA_PLATFORM=offscreen QT_ASSUME_STDERR_HAS_CONSOLE=1 \
    QML_IMPORT_PATH="$QMLDIR" QML2_IMPORT_PATH="$QMLDIR" timeout "${QML_TIMEOUT:-300}" "$@" 2>&1 || true
}

echo "==> reads a status file sitting beside the view (the Basecamp case)"
out=$(QML_XHR_ALLOW_FILE_READ=1 run "$QML" -I "$work" "$work/Harness.qml" "$work/status.json")
echo "$out" | grep -E "^qml: (PEERS|VERSION|SERVICES|SWITCHABLE|MODE|BOUNDHERE|  )" || true
peers=$(echo "$out" | sed -n 's/.*PEERS=\([0-9]*\).*/\1/p' | head -1)
[ "${peers:-0}" -gt 0 ] || {
    echo "FAIL: the view loaded but read no peers"
    echo "--- what qml said ---"
    echo "${out:-(nothing at all — the runtime produced no output)}" | head -30
    echo "--- qml modules present ---"
    ls "$QMLDIR" 2>/dev/null | head -20
    exit 1
}
echo "$out" | grep -q "TypeError\|ReferenceError\|is not a" && { echo "FAIL: script errors"; echo "$out"; exit 1; }

# The sections that are not the roster. A Repeater over an empty model renders
# perfectly, so without these the check would pass on a view that understood
# none of the payload the daemon has gained since.
svcs=$(echo "$out" | sed -n 's/.*SERVICES=\([0-9]*\).*/\1/p' | head -1)
[ "${svcs:-0}" -gt 0 ] || { echo "FAIL: read no services from a fixture that has three"; exit 1; }
echo "$out" | grep -q "ssh jimmy-crib.test.mesh:22 bound" \
    || { echo "FAIL: a bound port did not render as host:port (ADR-026)"; exit 1; }
# The name has to reach the mesh the port is on. The short form is answered by
# the first mesh alone, so an unqualified name for a peer on any other mesh
# points at an address on a network it is not on — the same bug three times.
echo "$out" | grep -q "jimmy-crib.mesh:22" && { echo "FAIL: an unqualified name for a peer on a second mesh"; exit 1; }
true
echo "$out" | grep -q "http://immich.jimmy-crib.test.mesh" \
    || { echo "FAIL: an announced service did not render as a URL (ADR-023)"; exit 1; }
echo "$out" | grep -q "DNS=resolving" \
    || { echo "FAIL: did not read the daemon's name-resolution state"; exit 1; }
echo "$out" | grep -q "VERSION=v0.9.1-test" \
    || { echo "FAIL: did not read the daemon's version"; exit 1; }
# A credential that has run out and one that never arrived are different
# things, and rendering them alike sends somebody chasing a renewal.
echo "$out" | grep -q "membership nothing ended" \
    || { echo "FAIL: an expired credential did not read as ended"; exit 1; }

# The settings section. A mesh switched off has no instance behind it, so it is
# absent from everything derived from the running meshes — and the list with the
# switch on it must not be one of those. That is how a mesh went missing.
echo "$out" | grep -q "SWITCHABLE=4 RUNNING=2" \
    || { echo "FAIL: a switched-off mesh is missing from the list that can switch it on"; exit 1; }
# Lit for the option in force, dim for the other. Fixed colours are why "on"
# appeared highlighted next to a mesh that was off.
echo "$out" | grep -q "mesh test on=false lit=#6b7680" \
    || { echo "FAIL: a switched-off mesh is not drawn as off"; exit 1; }
echo "$out" | grep -q "mesh default on=true lit=#35f0a0 primary=true" \
    || { echo "FAIL: the primary mesh is not lit, or was not recognised as primary"; exit 1; }
# The config and the running process disagree between a change and the restart
# that applies it; both have to reach the view or the click looks like a no-op.
# The switch that discloses bound ports must sit next to the ports it would
# disclose, carrying the mesh label — an unqualified host names an address on
# another network.
echo "$out" | grep -q "BOUNDHERE=2 \[ssh:22@vps.default.mesh:22\*,dev:3000@vps.default.mesh:3000\*\]" \
    || { echo "FAIL: this device's bound ports are missing or misnamed"; exit 1; }
echo "$out" | grep -q "MODE=Edge RUNNING=Core ANNOUNCE=true BOUND=true RELAY=true PORTMAP=true" \
    || { echo "FAIL: did not read the configured settings alongside the running ones"; exit 1; }
# The two states between a click and the restart that applies it. Each of these
# belonged to neither list once, and each time the section emptied or doubled.
echo "$out" | grep -q "mesh pending on=true .*state=\[starts at restart\]" \
    || { echo "FAIL: a mesh switched on but not yet started is not shown as pending"; exit 1; }
echo "$out" | grep -q "mesh leaving .*state=\[left · stops at restart\]" \
    || { echo "FAIL: a mesh left but still running is not shown as leaving"; exit 1; }

# Inside Basecamp only the sibling file resolves; the two below are for running
# outside it, where there is no sandbox. Removing the sibling is what forces
# the view past its first source.
rm -f "$work/status.json"

echo "==> falls back to an absolute path when there is no sibling file"
cp "$FIXTURE" "$work/absolute.json"
out=$(QML_XHR_ALLOW_FILE_READ=1 run "$QML" -I "$work" "$work/Harness.qml" "$work/absolute.json")
echo "$out" | grep -E "^qml: PEERS" || true
peers=$(echo "$out" | sed -n 's/.*PEERS=\([0-9]*\).*/\1/p' | head -1)
[ "${peers:-0}" -gt 0 ] || { echo "FAIL: did not fall back to the absolute path"; echo "$out" | head -20; exit 1; }
rm -f "$work/absolute.json"

echo "==> says why when nothing can be read"
# No file, and no core to ask: the view must name the problem rather than
# draw an empty mesh as if it were one.
out=$(run "$QML" -I "$work" "$work/Harness.qml" "$work/missing.json")
echo "$out" | grep -E "^qml: PEERS" || true
echo "$out" | grep -q "PROBLEM=\[no status" || { echo "FAIL: an unreadable status was not named"; echo "$out" | head; exit 1; }

echo "==> drives the settings through a stand-in core"
cp basecamp/test/CoreHarness.qml "$work/"
cp "$FIXTURE" "$work/core-status.json"
out=$(QML_XHR_ALLOW_FILE_READ=1 run "$QML" -I "$work" "$work/CoreHarness.qml" "$work/core-status.json")
echo "$out" | grep -E "^qml: (CALL|CHECK|FAIL)" || true
echo "$out" | grep -E "Error|TypeError|ReferenceError" | grep -v "^qml: CALL" && { echo "FAIL: script errors"; exit 1; }
echo "$out" | grep -q "^qml: FAIL" && { echo "FAIL: see above"; exit 1; }
echo "$out" | grep -q "^qml: CHECKS DONE" || { echo "FAIL: the core harness did not finish"; echo "$out" | tail -20; exit 1; }

echo
echo "status and settings OK"

# Shrooms Agents (docs/agents.md), against a stand-in core: it only runs
# inside Basecamp, so this is the one place it is exercised before a person
# opens it. Also saves a picture of it, for looking at.
echo
echo "==> the Agents panel"
# Its own module now (basecamp-agents), with its own Main.qml: a directory of
# its own, so the two views do not overwrite each other.
mkdir -p "$work/agents"
cp basecamp-agents/Main.qml basecamp-agents/test/AgentsHarness.qml "$work/agents/"
shot=${AGENTS_SHOT:-$work/agents.png}
out=$(run "$QML" -I "$work/agents" "$work/agents/AgentsHarness.qml" "$shot")
echo "$out" | grep -E "^qml: (FRESH|FINDTASKS|FINDSAME|DRAFTS|RECORDFOR|HOSTS|PROBED|ROWS|STREAMING|PROMPT|CALLS|ATTACHED|SENT|CONVERSATIONS|TAKEOVER|LISTWIDTH|PLANS|GLANCE|TASKROWS|TASKORDER|TASKNAME|ASKER|AGE|TASKROW1)" || true
expect() { echo "$out" | grep -qF "$1" || { echo "FAIL: $2"
    # Show what it actually said, so the next reader does not have to re-run it
    # by hand to find out (which is exactly what this line cost me on 2026-10-10).
    echo "  wanted: $1"
    echo "$out" | grep -F "${1%% *}" | head -3 | sed "s/^/  got:    /"
    exit 1; }; }
# The first one also says why, when the view did not load at all: a QML
# module the runner lacks (QtQuick.Dialogs, 2026-10-03) prints nothing else.
echo "$out" | grep -qF "HOSTS=" || { echo "$out" | head -20; echo "FAIL: the view did not load"; exit 1; }
# A script error in the view prints a warning and carries on; here it fails.
# SYNTAX errors too, and this is not theoretical: a missing `;` after a binding
# (2026-10-10) was reported as "Expected token `;`" and the view RECOVERED - it
# dropped that one binding, kept printing HOSTS=, and every assertion below
# passed. On the reviewer's Qt the same line failed the whole document to load.
# A parse error must fail here whichever way the runtime reacts to it.
if echo "$out" | grep -E "Main\.qml:[0-9]+:.*(TypeError|ReferenceError|is not a function|Cannot (read|assign)|Expected token|Unexpected token|SyntaxError|Expected a qualified name)"; then
    echo "FAIL: the view hit a script error"; exit 1
fi
# Another app's request for AI (ADR-084): an ai.session is answered with this
# module's core and the contract the app's core then calls; the sealed agent
# is the default where the machine has one. An ai.ask is one turn on a chosen
# session, its content sent as the document, answered with the final text.
expect "AIPAGE state=ask pick=sealed host=" "an app's request did not open the page, or the sealed agent is not the default"
expect "AISESSION r1 true shrooms_agents_core ai-session/1 sid-1 standard opened=new|true|fileverse state=|END" "an ai.session is not answered with this module's core and the contract, on a new sealed agent"
expect "AIASK r2 true Three bullets. standard turn={\"message\":\"Summarise it\",\"document\":\"The doc\"} closed=sid-2 state=|END" "an ai.ask is not one turn with its content as the document, answered with the final text, its session closed"
expect "INACTIVE=notes LISTED=shrooms" "a session idle for days is not listed apart, or a waiting one is (ADR-093)"
expect "LOGIN before=false needed=true opened=true waiting=waiting sent=abc123 checking=checking then=done email=owner@example.org needed=false" "logging a machine's Claude Code in from \"+ session\" (ADR-081) did not offer it, open the page, send the code or show it logged in"
expect "HOSTS=1 SESSIONS=2 ENTRIES=2 MESHES=home,office" "the agents were not listed, or a machine on two meshes is not one machine on both (it showed on whichever answered first)"
# The tasks panel's rows: grouped Needs you / Working / Stalled / Done unacked, with the
# acked one gone, the ages right, and each row carrying what a person needs to judge it.
expect "TASKROWS needs-you:m8:quiet 5m,blocked:m1:quiet 1h,blocked:m6:quiet 15m,working:m2:quiet 30m,working:m7:quiet 10m,stalled:m3:quiet 2h,unacked:m4:done 3h" "the task rows are not grouped and ordered as a person needs them: Needs you first, then oldest-first inside each group"
expect "TASKORDER needs-you,blocked,working,stalled,unacked labels=Needs you/Blocked/Working/Stalled/Done, unacked" "the task groups are not in the agreed order or named as agreed"
expect "TASKNAME named by the asker|From X: the request|the real ask|the worker's own summary|" "a task is not named by the asker's title, then the request's first line, then the summary"
expect "ASKER SPEL,jimmy,shrooms,pi5.office," "the asker is not read as a session: a caged one, or one with no session at all"
expect "AGE 30s,1h,10h," "the age is not in the units a person reads"
expect "TASKROW1 review:m8 | from=nothing.default to=review | latest=should I take the offer? | quiet 5m | hasref=false" "a row does not carry its title, asker, worker, latest line, labelled age"
expect "CAGED true,false" "a caged asker is not told apart from an uncaged one"
# --- the split that this change is about -----------------------------------------
# A session claim means an AGENT is being waited on ("Blocked"); a device means a PERSON
# ("Needs you"). Every expectation below ends with |END: expect() is a substring match, so
# an expected string that is a PREFIX of a wrong output cannot fail (the PANELFOLDED lesson).
expect "ASKERSESSION true,true,false,false,false|END" "a session claim is not told apart from a device-only asker"
expect "ROW2 waiting on shrooms · quiet 1h || jimmy → review  quiet 30m|END" "a blocked row does not say whom it waits on"
expect "QUESTION needs: should I take the offer? || needs: which of the two? ||  || |END" "the question is not shown on both waiting groups, or is shown where nobody is waiting"
expect "ACTS true,true,false,false,true,true,true,false|END" "an action is offered on a row it cannot work on"
expect "APATHS /v1/tasks/a:m1/answer /v1/tasks/a:m1/nudge /v1/tasks/a:m1/cancel|END" "an action does not go to the /v1/ route the core forwards"
expect "ABODY {\"text\":\"yes, take it\"} | true | false | {\"text\":\"\"}|END" "an answer is sent with the wrong key, or an empty one is sent as if it were an answer"

expect "AGELABEL quiet 1h,done 2h," "the age is not labelled for what it measures"
expect "BAREROW jimmy:no-title-1" "a task with no title leaves a gap instead of falling back to its id"
expect "ACKERR no such task | null | no reply" "an ACK the agent refused is not told apart from one that was accepted"
expect "PANEL [Needs you  1] m8 [Blocked  2] m1 m6 [Working  2] m2 m7 [Stalled  1] m3 [Done, unacked  1] m4" "the panel does not head each non-empty group, or a task that is both blocked and stalled is not in Needs you"
expect "PANELFOLDED [Needs you  1] m8 [Blocked  2] m1 m6 [Working  2] m2 m7 [Stalled  1] m3 [Done, unacked  1] |" "folded, the panel still lists the finished tasks (or lost their header)"
expect "FILESALLOW true,true,false,false,pi5/jimmy,pi5/jimmy,pi5/jimmy+atlas/*,atlas/* |" "who a session takes files from is not edited as MACHINE/SESSION or a whole machine, once each"
expect "MESHTOGGLE home,default+office, |" "ticking a mesh does not turn it on and off, in the machine's order"
expect "ACKEDHERE m8,m1,m6,m2,m7,m3 | m8,m1,m6,m2,m7,m3,m4" "an ACK does not take the row away at once, or an undone one does not come back"
expect "LINKS pi5/jimmy>laptop/review:2:blocked:2 · blocked,laptop/shrooms>laptop/review:2:blocked:2 · blocked" "a link does not carry the tasks on it, the most urgent tone does not win, or a CAGED asker's link silently vanished"
expect "LINKASKER ,laptop/shrooms,false,true |" "a device-only asker makes a board link, or a needs-you link is possible at all"

# QML delivers a click to the LAST sibling that accepts it, so the action links must sit
# ABOVE the row's MouseArea in document order - otherwise the MouseArea takes their click
# and "answer" opens the session instead of answering. ACK was already above it; answer,
# nudge and cancel were not, and the reviewer hit exactly that live on 2026-10-10.
#
# A source-order check, not a click test, and it says so: the harness has no delegate, so
# a real click cannot be simulated here. It fails when the order is wrong, which is what
# it is for.
python3 - <<'ORDER' || exit 1
import sys
src = open("basecamp-agents/Main.qml").read()
mi = src.index("root.openTaskRow(trow.modelData)")
mstart = src.rindex("MouseArea {", 0, mi)
bad = []
for name in ("answerLnk", "nudgeLnk", "cancelLnk", "ackLnk"):
    li = src.index('objectName: "' + name + '"') if 'objectName: "' + name + '"' in src else src.index("id: " + name)
    ci = src.rindex("Column {", 0, li)
    if not (mstart < ci):
        bad.append(name)
if bad:
    print("FAIL: the row's MouseArea is not below the Column holding " + ", ".join(bad))
    print("  QML gives the click to the last sibling that accepts it, so the MouseArea")
    print("  wins and the action opens the session instead of running")
    sys.exit(1)
print("  agents panel: answer, nudge, cancel and ACK all sit above the row's MouseArea")
ORDER
expect "LOAD laptop/review=6 owed,laptop/shrooms=2 asked,pi5/jimmy=2 asked" "a card does not show what it owes and what it is waiting for"
expect "NEEDSYOU true,false,false,false,false,false,false" "a card is amber without a needs-you task, or is not amber with one"
# This device first: an agent on the machine Basecamp runs on is no peer of it.
expect "PROBED=desk||local;laptop|office|fdb0:9afc:a5ef:388c" "this device's own agent is not looked for on its socket (audit F-24)"
# History before the conversation, the conversation's rows in order, the
# setting note, and the prompt still open.
expect "ROWS=you,said,you,said,tool,output,note,note,you,tool,prompt" "the conversation rows are wrong"
# Opened at its tail, and read in pieces until caught up (the stand-in core
# answers four events at a time, as the real one caps its replies).
expect "WATCH=fdb0:9afc:a5ef:388c:8264:7716:36fc:64eb shrooms 300" "the session was not opened at its tail"
expect "LOADED=11/11" "the session was not read to the end straight after opening"
expect "STILLBUSY=true true" "a search still running was taken as done"
expect "SEARCH=fdb0:9afc:a5ef:388c:8264:7716:36fc:64eb shrooms tests FOUND=2 BUSY=false" "the search was not asked of the core, or not read back"
expect "READING=true TEXT=Earlier: the tests, in a terminal." "a result from before the agent is not shown whole"
# Row 3: two earlier lines from the transcript, the first message, then it.
expect "JUMP lit=3 row=3 kind=said searchOpen=false stick=false reach=521,0" "a search result does not jump to its message"
expect "JUMPID abc-123,," "the message id is not read out of the task ref"
expect "JUMPROW true,false,false,false,false" "a jump matches something that is not the task's message"
expect "JUMPQ [shrooms task laptop/review:m1" "the search fallback does not look for the task id"
expect "ACKPATH /v1/tasks/jimmy:m1/ack,/v1/tasks//ack" "the ack path is not the one the core forwards"
expect "UNACKED a,d" "a bulk ack would sweep up a task that is still running or already acked"
expect "STABLE false,true,quiet 5m|quiet 1h" "a task row changes with the clock, so the panel moves under the cursor"
expect "BADGEHIT n=3 bad=0" "the link badges were not drawn where they can be tapped"
expect "TASKWATCH fd00::1 shrooms 300" "tapping a task opens its session with one event instead of the tail"
expect "LIVELINK n=1 pair=laptop/shrooms>laptop/jimmy count=1 tone=blocked" "the live-shaped link is not built from a real task"
expect "LIVEFILTER laptop/jimmy>laptop/shrooms n=1" "tapping that link's badge would show an EMPTY panel"
expect "PAIRKEY a/y>b/x|a/y>b/x|a/y>a/y|" "a link in the other direction is not the same link"
expect "DEEPJUMP litMax=20 want=20 has20=true evs=400 tail=401" "the jump to a task OUTSIDE the loaded tail never lights - the reviewer's live pass: nothing lit, nothing moves"
# A WIDENED TAIL MUST OPEN FRESH. The core's Hub::watch shows the kept copy of a
# session and ignores a larger POSITIVE tail, so the widening did nothing and jumpTo
# wanted a seq that was never loaded. The stub models that; this is the negative tail.
expect "fresh=true tails=300/-401" "the widened tail was asked for with the kept copy still in front of it"
# The race: the match fires while the core is still REPLAYING the widened tail, and
# every rebuild during the replay throws the position away - so the reader lands
# at the bottom. About half the live runs. The settle must wait for caught-up.
expect "settled=20 settledCaught=true" "the jump settled while the replay was still running, so the reader lands at the end"
expect "BESTHIT 5,3,true" "the jump lands on a later mention of the task instead of its arrival"
expect "PAIR laptop/review>pi5/jimmy,,1,1,0,2" "a link tap does not filter the panel to its own pair"
expect "BADGEAT a>b,,a>b,a>b,,," "a press is taken over a card that is not on a badge"
expect "PAIRLABEL a ↔ b,nocolon," "the filtered panel shows raw keys instead of names"
expect "FOLLOWING true,false,false,false,false" "the view follows the end while a jump is armed or pending"
# The automatic followers go through it. The harness has no real list geometry, so
# this is STATIC, and it is the half of the race that is in the ListView itself.
grep -q 'onContentHeightChanged: if (root.followingEnd(root.chatStick))' basecamp-agents/Main.qml \
    || { echo "FAIL: the list follows content growth without asking about a pending jump"; exit 1; }
grep -q 'onAtYEndChanged: if (atYEnd && root.followingEnd(root.chatStick))' basecamp-agents/Main.qml \
    || { echo "FAIL: the list re-sticks itself at its end while a jump is pending"; exit 1; }
grep -q 'onMovementEnded: root.chatStick = root.followingEnd(chatList.atYEnd)' basecamp-agents/Main.qml \
    || { echo "FAIL: a movement re-sticks without asking about a pending jump"; exit 1; }
# The ack path: /a2a/ is not forwarded by the core, so an ack could never work
# from Basecamp at all. The path itself is pinned above (ACKPATH); this says the
# call uses it.
# No infinite animations in the views: one keeps the window repainting at vsync
# for as long as it runs, ~50 frames a second on the Duet tablet (2026-10-15).
! grep -n 'Animation.Infinite' basecamp-agents/Main.qml basecamp/Main.qml \
    || { echo "FAIL: an infinite animation repaints the whole window all the time; blink with a Timer"; exit 1; }
# No attached ToolTips: a shared popup whose item a list rebuild destroyed
# crashed Basecamp in QQuickPopup::overlayEvent (2026-10-19); showHint instead.
! grep -n 'ToolTip\.' basecamp-agents/Main.qml basecamp/Main.qml \
    || { echo "FAIL: an attached ToolTip can outlive its row and crash Basecamp; use root.showHint"; exit 1; }
grep -q 'ackPath(row.id)' basecamp-agents/Main.qml \
    || { echo "FAIL: an ack does not go to the /v1/ path the core forwards"; exit 1; }

# A badge must carry the key the panel filters on. The tap cannot be driven here (a
# harness cannot click through layers), and this is the line that was wrong: the
# badge built its own "from>to" while the panel sorted its pair, so a tap filtered
# to a pair no row had and the panel came out empty.
grep -q 'pair: pairKeyOf(lb.from, lb.to)' basecamp-agents/Main.qml \
    || { echo "FAIL: a badge does not carry the pair the panel filters on"; exit 1; }
grep -q 'pair: lb.from + ">"' basecamp-agents/Main.qml \
    && { echo "FAIL: a badge builds its own unsorted pair again"; exit 1; }

# The clear control and the badge hit target are STATIC checks, and I am saying so:
# the panel is only instantiated when it has rows or a filter, and this harness's
# taskPanelList is empty (it reads the live hosts), so the object is not there to
# read. The behaviour behind them - the pair a row belongs to, and the filter
# itself - IS pinned above, purely (PAIR).
grep -q 'objectName: "allTasks"' basecamp-agents/Main.qml \
    || { echo "FAIL: no way back from a filtered panel"; exit 1; }
grep -q 'visible: root.linkFilter !== ""' basecamp-agents/Main.qml \
    || { echo "FAIL: the clear control is not tied to the filter"; exit 1; }
grep -q 'root.linkFilter = pair' basecamp-agents/Main.qml \
    || { echo "FAIL: tapping a link badge does not filter the panel"; exit 1; }
# The canvas sits on top of the cards, so the badge area MUST decide on press and
# hand back a press that is not on a badge. Accepting every press here killed every
# card tap on the board (the reviewer found it). The hit test itself is pinned above.
grep -q 'onPressed: (mouse) => { mouse.accepted = root.badgeAt' basecamp-agents/Main.qml \
    || { echo "FAIL: the badge area would swallow every card tap on the board"; exit 1; }
expect 'QUESTION open=true before=null posted={"allow":true,"answers":{"Which user?":"agent","What else?":"voice, logs"}} after=false [answered: agent; voice, logs from desk]' "a question is not offered, answered or closed"
expect 'LINKMD=see <https://pi.dev>, or [docs](https://x.io/a) and `curl http://no.pe`' "a bare URL in the model's text is not a link, or code or a link was touched"
expect '<https://already.io>' "an autolink was wrapped twice"
if echo "$out" | grep -qF '<http://in.code>' || echo "$out" | grep -qF '<<https://already.io>>'; then echo "FAIL: a URL in a code block or an autolink was made a link again"; exit 1; fi
expect 'LINKPLAIN=<span style="white-space:pre-wrap">a &lt;b&gt; &amp; <a href="http://vps.office.mesh:8099/x" style="color:#5AA9FF">http://vps.office.mesh:8099/x</a>.</span>' "a bare URL in typed text is not a link, or the text is not escaped"
expect 'LINKBOLD=see **<https://x.io/a.md>** and _<https://y.io/b>_ | <span style="white-space:pre-wrap">**<a href="https://x.io/a*b" style="color:#5AA9FF">https://x.io/a*b</a>**</span>' "emphasis around a URL was taken into the link"
expect "EXPLAIN=true,no session" "a core older than the view is not explained"
expect "OPENURL=https://example.org/a refused=true" "a link is not handed to the core to open, or a refused one is lost"
expect "FLAKY stayed=laptop:2 now=true later=false forgotten=0 renamed=laptop" "a machine that misses a round vanishes, or is never greyed or forgotten"
expect 'STARRED=laptop/shrooms rest=notes sent={"starred":true}' "a starred session is not listed first, or the star not kept on the agent"
expect 'UNSTARRED=0 sent={"starred":false}' "a session cannot be unstarred"
expect "KEPT seqs=1,2,3 kept=1759500000000 working=false then=1,2,3,4 kept=0 rows=4" "a session's kept copy is not shown while its machine is away, or not replaced once it answers"
expect 'SPEAKABLE="Results\nThe agent found three papers and go test passed.\n\n(go code)\n\nSee link for more."' "a reply is not read as prose"
expect "UNDERSCORE=built basecamp_voice_core.lgx for x86_64, really" "underscores inside a word are dropped"
expect "CZECH=true,false" "Czech is not told from English"
expect 'SPEAK sentences="Running them|\nFirst session.go, line 654 is fixed.|Then tests." key=shrooms/3 paused=true lit=true read="en:Running them|en:Running them|en:First session.go, line 654 is fixed.|en:Then tests." done=true auto=[cs:Hotovo, všechno běží.] then=[cs:Hotovo, všechno běží.|en:Second reply.] queue=0' "replies are not read sentence by sentence, paused, resumed, skipped and lit, or auto-play reads the past, tool calls, or the same reply twice"
expect "USAGE asked=/v1/usage?since=D who=laptop:2.0k,nothing:900 agent=laptop/notes:5,laptop/shrooms:3 where=laptop:8 model=ollama/qwen3,claude-opus-5[1m] bycost=nothing,laptop busy=1h 0m since7=2026-09-29 sinceAll=[] first=laptop:true then=0" "usage is not asked of each machine in the background, or not summed by who, where and which model"
expect "GLANCE 21/0 50/1 80/2 30/2 live=62/1" "the usage link does not colour the session quota amber from half and red from 80%"
expect "PLANS n=1 windows=five_hour,seven_day merged=1:desk+laptop:rejected status=[limit reached (5 hours) — back at T] warn=[past 98% of 5 hours] label=7 days" "plan limits are not read, grouped by account or worded as on the phone"
expect "VOICE before=[Replies are read with speech-dispatcher (espeak), which sounds robotic.] during=[downloading Piper (25 MB)…] after=[Natural voice: Piper, en_US-lessac-medium. Replies are read with it.] calls=state,setup,state" "the voice section does not say what reads, or does not set the natural voice up"
expect "CARDCLICK found=true deferred=true" "a click on a session card runs its work inside the card, which a refresh can destroy"
expect "PLACEHOLDER first=[reaching laptop…] then=[no messages yet]" "an empty pane does not say it is loading, or that it is empty"
expect "REMADE watch=fdb0:9afc:a5ef:388c:8264:7716:36fc:64eb shrooms -300 rows=0" "a copy of a session since made again is not dropped"
expect "STOPPED=/v1/sessions/shrooms/interrupt" "stopping the reply does not interrupt the session"
expect "COPYCODE links=2 first=ssh-keygen -t ed25519 copied=true said=copied 2 lines" "code in a reply does not copy itself when clicked"
expect "QUOTATAG shown=1 label=QUOTA · back T,,QUOTA" "a session out of quota is not set apart in the session list"
expect "CAGETAG shown=1 words=desktop, GitHub login" "a caged session is not marked in the session list"
expect 'ACCEPTCAGED /v1/sessions/shrooms/settings {"accept_caged":true} said=session shrooms takes tasks from caged agents' "whether a session takes tasks from caged agents cannot be set"
expect 'CAGEDASKS laptop/fileware=Publish 0.6+shrooms:m2,atlas/x=Hi allow=/v1/sessions/shrooms/settings {"accept_caged_from":["laptop/fileware"]} decline={"decline_tasks_from":"atlas/x"}' "tasks held from caged agents cannot be allowed or declined one cage at a time"
nd=$(echo "$out" | sed -n 's/.*NODOUBLE before=\([0-9]*\) after=\([0-9]*\).*/\1 \2/p')
[ -n "$nd" ] && [ "${nd% *}" = "${nd#* }" ] || { echo "FAIL: a read from where one had already read shows events twice (replies doubled, 2026-10-16): $nd"; exit 1; }
expect 'STREAMONLY rebuilt=0 grew=true' "pieces of a streaming reply rebuild the whole conversation (85% of a core on the Duet while streaming)"
expect 'ALLMESH sessions=SPEL,k11,reviewer k11=fd7b::1@home spel=fdb0::1' "a session on one mesh only is missing under all meshes"
expect 'MESHPICK meshes=home,office home=k11@home,laptop@home all=2 switch=1' "the agents cannot be shown one mesh at a time"
expect 'HERE first=k11:true second=laptop:false' "the machine Basecamp runs on is not first in the list, or not marked"
expect 'COREEVENT read=true interval=3000 subscribed=shrooms_agents_core/agentChanged' "the view does not subscribe to the core's agentChanged, read on it, or fall back to a slow safety-net poll"
expect 'POLL busy=300/true hidden=300/true' "the open session is not polled fast while it works, or stops when the host says the view is hidden (Basecamp 0.3.1 says so while it is on screen: 0.51.1 never listed an agent)"
expect 'RATE 42.4 tok/s|186 tok/s||' "the model's speed is not shown, or shown when not known"
expect 'CAGELIMITS /v1/sessions/shrooms/cage/limits {"memory":"16g","cpus":"8"}' "a cage's memory and CPUs cannot be set"
expect 'ROLES /v1/sessions/shrooms/settings {"skills":[{"name":"Basecamp apps","description":"QML views","tags":["basecamp","qml"]},{"name":"Android","description":"","tags":[]}],"responsibilities":["publishes to the LAN repos"]} back="Basecamp apps: QML views #basecamp #qml\nAndroid" note=good at: Basecamp apps, Android; responsible for: publishes to the LAN repos — set from phone.office old=false/true/true' "a session's skills and responsibilities are not set as written, or not noted"
expect 'MODELSET /v1/sessions/shrooms/settings {"model":"venice/claude-haiku-5-5"} note=model set to haiku from phone.office|model back to its machine'"'"'s default' "a session's model cannot be chosen, or its change is not noted"
expect 'CAGED open=true offer=true moved=/v1/sessions/shrooms/cage {"cage":{"image":"localhost/shrooms-workbench:desktop","github":true}} out={"cage":null}' "a session is not moved into a cage with its options, or out of it"
expect "RESTARTED=/v1/sessions/shrooms/restart SAID=restarted session shrooms" "restart does not restart the session"
expect "OUTSIDE=true,heartbeat" "a turn the harness started is not marked as such"
expect "FORMCLOSED=true" "opening a session leaves the new-session form in front of it"
expect 'CAGE offered=true sent={} reset=true label=caged, desk={"image":"localhost/shrooms-workbench:desktop","nix":true,"shared":true} sealed={"image":"localhost/shrooms-workbench:desktop","sealed":true} words=sealed, desktop note=[moved into a cage (desktop, GitHub login) from laptop.office|taken out of its cage]' "a cage is not offered where the machine has podman, not asked for with its image and options, or its moves are not noted (a sealed one is never sent the shared folder)"
expect "HARNESS offered=claude,pi sent=pi auto=false label=[pi][]" "another harness is not offered, or a session of it not asked for"
expect "STREAMING=[Pushing **now**…] WORKING=true" "the streamed reply is not shown as it grows"
expect "CONTEXT=67% of 1M MODEL=opus-5 1m" "context and model are not read from the session"
expect "PROMPT open=true id=p1" "the waiting prompt is not offered"
# Events (the copy kept by the core) before the transcript (agentGet): asked
# first, the transcript held the pane blank for a round trip over the mesh.
expect "AIDOWN down=true state=ask answered=0|END" "a machine that cannot be reached is not said so, or Allow still sends the request there"
expect "CALLS=agentPeers,agentsFindSince,agentWatch,agentOutbox,agentEvents,agentJobs,agentGet,agentPost,agentKeep,agentQueueFiles,agentRecord,agentUnqueue" "the core was not called as expected, or the transcript is asked for before the events are shown"
# A file and a voice note: the file is named in the next message, once, and
# the transcript lands in the composer, not sent on its own.
expect "ATTACHED=1 shot.png STICK=true" "a picked file was not attached at once, or under another name"
expect "COMPOSER=[ahoj, tady Vašek]" "the voice note's text did not land in the message box"
expect "OUTBOX=1,2 voice=voice label=[QUEUED · waiting for laptop — connect: no route to host]" "a message or voice note does not go through the outbox, or is not shown queued"
expect "CANCELLED=1" "a queued voice note cannot be taken back"
expect "FRESH new=/v1/sessions/shrooms/new allow=/v1/sessions/shrooms/settings {\"fresh_by_agents\":true}" "a fresh conversation, or allowing other agents to ask for one, did not reach the agent"
expect "FINDTASKS tasks grew=true" "a change to tasks alone did not reach the machine's entry, or sent the hosts again"
expect "FINDSAME same kept=true" "finding again with nothing changed was carried and rebuilt, not answered \"same\""
expect "DRAFTS other=[] back=[for the first]" "a session's draft is shown in another, or not kept for its own"
expect "RECORDFOR dialog=true to=shrooms cancelled=1 closed=true" "a voice note went to the session open when it stopped, not the one it was recorded for, or cancel sent it"
expect "VOICE first=voicenote failed=true:model not found retry=/v1/sessions/shrooms/voice/v1/retry then=you:true:ahoj notes=0" "a voice note does not show its way to a turn"
expect 'SENT="look files=/home/x/.local/share/shrooms/outbox/b-19a2b-3c4-0-shot.png" ATTACHED_AFTER=0' "the attachment was not queued with the message"
# Taking over a terminal's conversation: listed with the terminal that may
# hold it, named after its directory without colliding with "shrooms", and
# continued by id — then opened.
expect "CONVERSATIONS=2 TERMINAL=cl-logos-vpn NAME=shrooms-2" "conversations, or the name for one, are wrong"
expect "LISTWIDTH kept=true dragged=true grew=true" "the session list does not keep its width beside a long line, or does not follow the divider"
expect "TAKEOVER name=shrooms-2 resume=c-new open=shrooms-2" "taking a conversation over did not continue it by id"
expect "CONVEMPTY loaded=true n=0" "an agent with no conversations of its own still reads as looking"
# Deleting a session: the dialog says what is kept and what is cut off, and
# the session is removed by its own path, then closed.
expect "DELETETEXT=true,true" "the delete dialog does not say what is lost and what is kept"
expect "DIALOG=true" "delete did not ask first"
expect "RENAMEDIN=logos," "a rename in the stream is not followed only from the name open"
expect 'RENAMED=/v1/sessions/shrooms-2/rename {"name":"logos"} MOVED=fdb0:9afc:a5ef:388c:8264:7716:36fc:64eb,shrooms-2,logos OPEN=logos' "renaming did not rename, move the copy, and reopen"
expect "CREDITS n=1 machines=pi5+proteus line=5.40 DIEM left today · USD -0.03" "a shared key is not one credits entry"
expect "RENEWED n=1 machines=atlas+laptop share=0.28 alone=true,0,[] glance=0" "a reading whose window reset still shows its share"
expect "TASKS note=task proj:m1 stalled — no progress after 5 reminders | 2 tasks | ⚠ a task stalled — no progress after the reminders" "tasks are not shown"
expect "FORECAST at this pace: runs out 13:40 — before it resets | at this pace: about 80% at the reset — it lasts | at this pace: about 3.0 DIEM left at the refill" "the forecast is not shown"
expect "MDHTML 111111111111111111" "Markdown is not drawn as the phone draws it"
expect "NARROW fits=true gives=true" "+ session is pushed out of a narrow list by the mesh names"
expect "HOSTSCROLL=180 TOP=0" "the session list jumps on a refresh, or back down after the reader scrolled to the top"
expect "MORE=450|— 700 earlier events not loaded · load 150 more —|— 90 earlier events not loaded · load them —" "loading more is not a step at a time"
expect "DELETED=/v1/sessions/logos OPEN=none" "deleting did not remove the open session"
expect "BOARD cards=pi5/jimmy,laptop/shrooms,laptop/notes,proteus/review edges=proteus/review>laptop/notes:input-required,laptop/shrooms>pi5/jimmy:stalled,pi5/jimmy>proteus/review:working drawn=3 list=false flow=true tasks=3" "the board does not show every session, or the links between agents working on each other's tasks"
expect "BOARDOPEN open=jimmy withlist=true esc=true,true back=true,true,true,false" "a card on the board does not open its session beside the list, Esc does not bring the board back (or takes it from a dialog), or the board does not come back in its place"
echo "agents panel OK${AGENTS_SHOT:+ (picture: $shot)}"

# The task controls, by CLICKING them: answer / nudge / cancel / ack.
#
# Why this is a separate test and not more greps above: every assertion in this
# file is a SOURCE-ORDER check — it greps Main.qml. That proves a handler is
# wired, NOT that a click reaches it. A MouseArea sitting above a button
# swallows the click and every grep above still passes; that already cost a
# round on ACK (2026-10-10), and the panel's other controls were never clicked
# at all until now.
#
# So this drives the real, unmodified Main.qml with QtTest's
# TestCase.mouseClick — hit-tested synthetic clicks through Qt's actual input
# pipeline, the path a finger takes, not calls to the handler functions. It
# asserts by CAPTURED REQUEST: answer posts /answer with the typed text, nudge
# and ack post theirs, cancel is two-step (the first tap arms and sends
# NOTHING), nudge appears only on a blocked task, and a click on a control does
# not also fall through to the row's "open the session" area.
#
# It is not vacuous: giving that row's MouseArea `z: 99` (the swallow shape)
# makes 6 of its 10 tests fail, which is how we know it can fail at all.
echo
echo "==> the task controls, by clicking them"
# qmltestrunner ships in the same bin directory as the qml runtime
# (qt6-declarative-dev-tools), but on Ubuntu the runtime found first is the
# /usr/bin/qml6 link and the runner is not beside the link: it is beside what
# the link points at. That hid behind an earlier failure until 2026-11-12.
QMLTEST=""
for candidate in \
    "$(dirname "$QML")/qmltestrunner" \
    "$(dirname "$(readlink -f "$QML")")/qmltestrunner" \
    $(command -v qmltestrunner6 2>/dev/null) \
    $(command -v qmltestrunner 2>/dev/null) \
    /usr/lib/qt6/bin/qmltestrunner \
    $(ls -d /usr/lib/*/qt6/bin/qmltestrunner 2>/dev/null | head -1)
do
    [ -x "$candidate" ] && { QMLTEST=$candidate; break; }
done
if [ -z "$QMLTEST" ]; then
    echo "FAIL: no qmltestrunner beside $QML" >&2
    echo "  (qt6-declarative-dev-tools ships both; this is the package question" >&2
    echo "   that the qml discovery above already had to answer once)" >&2
    ls -1 "$(dirname "$QML")" 2>/dev/null | head -20 >&2 || true
    exit 1
fi
mkdir -p "$work/liveclick"
cp basecamp-agents/Main.qml basecamp-agents/test/tst_liveclick.qml "$work/liveclick/"
out=$(run "$QMLTEST" -input "$work/liveclick/tst_liveclick.qml")
echo "$out" | grep -E "^(PASS|FAIL|Totals)" || true
# The WHOLE totals line, anchored at BOTH ends: "10 passed, 0 failed" is a
# prefix of a run that also skipped or blacklisted something, and a substring
# match cannot tell the two apart (the PANELFOLDED lesson). The duration is
# optional because the runner appends `, 4339ms` — found by running this gate
# rather than by reading the runner's output format.
echo "$out" | grep -qE '^Totals: 10 passed, 0 failed, 0 skipped, 0 blacklisted(, [0-9]+ms)?$' \
    || { echo "FAIL: a click did not reach its control, or the test did not run"; \
         echo "  wanted: Totals: 10 passed, 0 failed, 0 skipped, 0 blacklisted"; \
         echo "$out" | tail -20; exit 1; }
echo "task controls OK"
