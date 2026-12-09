package xyz.vpavlin.shrooms

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

// ADR-093: a watcher that backs off while nothing happens, and sessions that
// have been quiet for days listed apart.
class QuietTest {
    private val day = 24L * 3600 * 1000
    private val now = 100 * day

    @Test fun liveKeepsItsPace() {
        val live = AgentWatch.Background.LIVE
        assertEquals(15_000L, AgentWatch.nextDelay(live, true, 10))
        assertEquals(60_000L, AgentWatch.nextDelay(live, false, 10))
    }

    @Test fun saverDoublesWhileQuietUpToFiveMinutes() {
        val saver = AgentWatch.Background.SAVER
        assertEquals(listOf(60_000L, 120_000L, 240_000L, 300_000L, 300_000L),
            (0..4).map { AgentWatch.nextDelay(saver, false, it) })
        assertEquals(listOf(15_000L, 30_000L, 60_000L), (0..2).map { AgentWatch.nextDelay(saver, true, it) })
        // However long it has been quiet.
        assertEquals(300_000L, AgentWatch.nextDelay(saver, true, 1000))
    }

    private fun sess(n: String, daysAgo: Long, state: String = "idle", star: Boolean = false) =
        AgentSession(n, "/x", state, 0, false, 1, lastTime = now - daysAgo * day, starred = star)

    @Test fun whatCountsAsInactive() {
        assertTrue(isInactive(sess("old", 4), now))
        assertFalse(isInactive(sess("recent", 2), now))
        assertFalse(isInactive(sess("starred", 30, star = true), now))
        assertFalse(isInactive(sess("busy", 30, state = "working"), now))
        assertFalse(isInactive(sess("asking", 30, state = "waiting"), now))
        // A reply not read yet keeps it in its machine's list.
        assertFalse(isInactive(sess("unread", 30), now, keep = true))
        // Never active: nothing to judge by, so it stays.
        assertFalse(isInactive(sess("new", 0).copy(lastTime = 0), now))
    }

    @Test fun inactiveSessionsLeaveTheirMachine() {
        val hosts = listOf(
            AgentHost("vps", "home", "fd::1", listOf(sess("web", 1), sess("old", 9))),
            AgentHost("atlas", "office", "fd::2", listOf(sess("misc", 5))),
        )
        val (rest, inactive) = splitInactive(hosts, now)
        assertEquals(listOf("atlas/misc", "vps/old"), inactive.map { it.first.name + "/" + it.second.name })
        assertEquals(listOf(listOf("web"), emptyList<String>()), rest.map { h -> h.sessions.map { it.name } })
    }
}
