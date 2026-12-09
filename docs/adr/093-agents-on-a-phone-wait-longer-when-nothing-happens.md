# 093. Agents on a phone wait longer when nothing happens; quiet sessions are listed apart

**Status:** accepted 2026-12-09 by the owner ("can we start backing off with
the polls up to the point where we poll every couple minutes?", and "hide
sessions that are unused for multiple days … just this visual hidden thing";
"👍 Go ahead"). Built in the Android app and the Basecamp view; to be measured
on the owner's phone. Part of the battery work in #53 and #56, beside
ADR-092.

## Context

Shrooms Agents on a phone keeps a foreground service, with its permanent
notification, so that it can tell you an agent replied or needs you. Its
watcher asks every agent machine for the session list every 15 s with the
screen on and every 60 s with it off, whether or not anything has changed.

On mobile data each check keeps the radio up for seconds after it. A check a
minute keeps it awake much of the time: the same effect that drained the phone
through Shrooms (ADR-088). The checks go over the mesh, so they also wake
Shrooms' tunnels, which works against an idle phone (ADR-092). Most of a
phone's day, nothing on any agent changes.

Separately, the session list grows: sessions the owner hasn't spoken to for
days sit among the ones in use. Closing them would lose them; the owner wants
them out of the way, not gone.

## Decision

**With the app closed, the watcher backs off while nothing changes, and the
owner chooses how it runs: Live, Battery saver (the default) or Off.**

- **Battery saver.** The first wait is as before: 15 s with the screen on,
  60 s off. After every round in which nothing changed it doubles, up to five
  minutes. Any change, or the screen coming on, makes it quick again. A
  change is a session whose events, state, held tasks or stalled tasks moved.
  Opening the app is unaffected: its screens fetch for themselves.
- **Live** is today's behaviour. **Off** stops the watcher and its permanent
  notification. Android may then close the app, and news shows only when it is
  opened.
- Set from the Agents screen's "updates" link, kept on the device.

**Sessions with nothing for three days are listed apart, folded, at the end:
"INACTIVE · n", in the phone app and in Basecamp.**

- Inactive: not starred, not working or waiting, no reply unread on this
  device (the phone), and its last event over three days ago.
- Nothing is closed or stopped. A session comes back into its machine's list
  the moment it does anything, a message from another agent included.
- Worked out on each device from `last_time`, which every agent already
  sends; no agent change.

## Consequences

- On Battery saver, a notification with the screen off can come up to five
  minutes after the reply, not one.
- Off means no notifications at all with the app closed. That is the owner's
  choice to make, and the dialog says so.
- A session someone wants at hand whatever its age is starred, which keeps it
  out of the inactive list.

## How we'll know

As for vc97 and ADR-092: `dumpsys batterystats --reset`, an hour of ordinary
use, Shrooms Agents' mAh an hour and its mobile-radio-active time, before and
after, on the real phone.

## What would change our mind

- If notifications arriving minutes late matter more than the battery saved,
  the cap comes down or Live becomes the default.
- If three days is wrong in use, the number changes. A manual "hide", kept on
  the agent like the star, is the next step if the automatic list isn't
  enough.
