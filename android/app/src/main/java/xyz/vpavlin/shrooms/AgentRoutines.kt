package xyz.vpavlin.shrooms

import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.time.LocalDateTime
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter

/**
 * Routines (ADR-099): what a session does on its own, on a schedule. A check
 * is a command run first without the model; the session is woken only when
 * it printed something new. As Basecamp shows them: in a session's settings,
 * and all of them together.
 */
object Routines {
    private val stamp = DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm")
    private val shortAt = DateTimeFormatter.ofPattern("EEE d MMM HH:mm")
    private val hm = DateTimeFormatter.ofPattern("HH:mm")

    fun parse(s: String): OffsetDateTime? = runCatching { OffsetDateTime.parse(s) }.getOrNull()

    /** "daily 08:00", "every 2 weeks, Mon 08:00", "once, 4 Jan 08:00". */
    fun whenText(r: Routine): String {
        val d = parse(r.start)?.atZoneSameInstant(ZoneId.systemDefault()) ?: return ""
        val t = d.format(hm)
        if (r.freq.isEmpty()) return "once, " + d.format(DateTimeFormatter.ofPattern("d MMM")) + " " + t
        val unit = mapOf("daily" to "day", "weekly" to "week", "monthly" to "month", "yearly" to "year")[r.freq] ?: r.freq
        val at = when (r.freq) {
            "weekly" -> d.format(DateTimeFormatter.ofPattern("EEE")) + " " + t
            "monthly" -> "the ${d.dayOfMonth}., $t"
            "yearly" -> d.format(DateTimeFormatter.ofPattern("d MMM")) + " " + t
            else -> t
        }
        return (if (r.interval <= 1) r.freq else "every ${r.interval} ${unit}s,") + " " + at
    }

    fun nextText(r: Routine): String = when {
        !r.enabled -> "paused"
        r.next.isEmpty() -> "not due again"
        else -> "next " + (parse(r.next)?.atZoneSameInstant(ZoneId.systemDefault())?.format(shortAt) ?: r.next)
    }

    fun lastText(r: Routine): String {
        val x = r.runs.lastOrNull() ?: return "not run yet"
        val at = parse(x.ran)?.atZoneSameInstant(ZoneId.systemDefault())?.format(DateTimeFormatter.ofPattern("EEE HH:mm")).orEmpty()
        return "$at: ${x.result}"
    }

    fun nextMs(r: Routine): Long = if (!r.enabled) 0 else parse(r.next)?.toInstant()?.toEpochMilli() ?: 0

    fun summary(rs: List<Routine>): String {
        if (rs.isEmpty()) return "none"
        val soon = rs.map { nextMs(it) }.filter { it > 0 }.minOrNull()
        return "${rs.size} " + (if (rs.size == 1) "routine" else "routines") +
            (soon?.let { " · next " + java.time.Instant.ofEpochMilli(it).atZone(ZoneId.systemDefault()).format(shortAt) } ?: "")
    }

    /** Tomorrow at 08:00, as the form shows it. */
    fun defaultStart(): String = LocalDateTime.now().plusDays(1).withHour(8).withMinute(0).format(stamp)

    fun localStamp(rfc: String): String = parse(rfc)?.atZoneSameInstant(ZoneId.systemDefault())?.format(stamp).orEmpty()

    // Seconds always written: OffsetDateTime.toString() leaves them out when
    // they are zero ("2026-12-22T07:00+01:00"), which is not RFC 3339 and the
    // agent refused it (the first routine saved from the phone, 2026-12-21).
    private val rfc = DateTimeFormatter.ofPattern("yyyy-MM-dd'T'HH:mm:ssXXX")

    /** "2026-12-22 08:00" in this phone's zone, as RFC 3339; null if it is not that. */
    fun toRfc(local: String): String? = runCatching {
        LocalDateTime.parse(local.trim(), stamp).atZone(ZoneId.systemDefault()).toOffsetDateTime().format(rfc)
    }.getOrNull()

    /** A routine's start as the agent said it, written back the same way. */
    fun rfcOf(r: Routine): String = parse(r.start)?.format(rfc) ?: r.start

    fun draftOf(r: Routine) = RoutineDraft(r.id, r.title, localStamp(r.start), r.freq, r.interval, r.checks, r.prompt, r.enabled)
}

/** A session's routines, in place under its row in the settings. */
@Composable
fun RoutinesPanel(client: AgentClient, session: String, onChanged: (List<Routine>) -> Unit) {
    var list by remember { mutableStateOf<List<Routine>?>(null) }
    var paused by remember { mutableStateOf("") }
    var draft by remember { mutableStateOf<RoutineDraft?>(null) }
    var said by remember { mutableStateOf("") }
    // What the last "run now" did, in one line.
    var ran by remember { mutableStateOf("") }
    var round by remember { mutableStateOf(0) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(round) {
        withContext(Dispatchers.IO) { runCatching { client.routines(session) } }
            .onSuccess { (rs, p) -> list = rs; paused = p; onChanged(rs) }
            .onFailure { said = "could not read them: ${it.message}"; list = list ?: emptyList() }
    }
    fun change(what: String, call: () -> Unit) {
        scope.launch {
            withContext(Dispatchers.IO) { runCatching(call) }
                .onSuccess { said = ""; draft = null; round++ }
                .onFailure { said = "could not $what: ${it.message}" }
        }
    }
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("What it does on its own, on a schedule. A check is a command run first without the model; it is woken only when " +
            "the check printed something new, and is sent the prompt with what it printed. Without a check, the prompt is sent every time.",
            style = MaterialTheme.typography.bodySmall, color = Palette.Ash)
        if (said.isNotEmpty()) Text(said, style = MaterialTheme.typography.labelSmall, color = Palette.Rust)
        if (paused.isNotEmpty()) Text("none runs: $paused", style = MaterialTheme.typography.labelSmall, color = Palette.Amber)
        if (ran.isNotEmpty()) Text("ran now — $ran", style = MaterialTheme.typography.labelSmall, color = Palette.Phosphor)
        val d = draft
        if (d == null) {
            val rs = list
            if (rs == null) Text("…", color = Palette.Ash)
            rs?.forEach { r ->
                Column(Modifier.fillMaxWidth().padding(vertical = 4.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text("⏱ " + r.title, style = MaterialTheme.typography.bodyMedium, color = if (r.enabled) Palette.Bone else Palette.Ash,
                            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                        Text("run now", style = MaterialTheme.typography.labelSmall, color = Palette.Phosphor,
                            modifier = Modifier.clickable {
                                scope.launch {
                                    withContext(Dispatchers.IO) { runCatching { client.runRoutineNow(session, r.id) } }
                                        .onSuccess { said = ""; ran = "${r.title}: $it"; round++ }
                                        .onFailure { said = "could not run it: ${it.message}" }
                                }
                            }.padding(6.dp))
                        Text("edit", style = MaterialTheme.typography.labelSmall, color = Palette.Sky,
                            modifier = Modifier.clickable { draft = Routines.draftOf(r) }.padding(6.dp))
                        Text(if (r.enabled) "pause" else "resume", style = MaterialTheme.typography.labelSmall, color = Palette.Ash,
                            modifier = Modifier.clickable { change("change it") { client.saveRoutine(session, Routines.draftOf(r).copy(
                                start = Routines.rfcOf(r), enabled = !r.enabled)) } }.padding(6.dp))
                        Text("remove", style = MaterialTheme.typography.labelSmall, color = Palette.Rust,
                            modifier = Modifier.clickable { change("remove it") { client.removeRoutine(session, r.id) } }.padding(6.dp))
                    }
                    Text(Routines.whenText(r) + " · " + Routines.nextText(r), style = MaterialTheme.typography.labelSmall, color = Palette.Ash)
                    Text("last: " + Routines.lastText(r), style = MaterialTheme.typography.labelSmall, color = Palette.Ash,
                        maxLines = 2, overflow = TextOverflow.Ellipsis)
                    if (r.checksOff) Text("its check does not run: the session wrote it, outside a cage. Read it, and save to allow ›",
                        style = MaterialTheme.typography.labelSmall, color = Palette.Amber,
                        modifier = Modifier.clickable { draft = Routines.draftOf(r) })
                }
            }
            Text("+ add a routine", style = MaterialTheme.typography.labelMedium, color = Palette.Phosphor,
                modifier = Modifier.clickable { draft = RoutineDraft(start = Routines.defaultStart()) }.padding(vertical = 6.dp))
        } else {
            RoutineForm(d, onChange = { draft = it }, onCancel = { draft = null }) {
                val rfc = Routines.toRfc(d.start)
                if (rfc == null) said = "first: as 2026-12-22 08:00"
                else change("save it") { client.saveRoutine(session, d.copy(start = rfc)) }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RoutineForm(d: RoutineDraft, onChange: (RoutineDraft) -> Unit, onCancel: () -> Unit, onSave: () -> Unit) {
    val text = MaterialTheme.typography.bodySmall.copy(color = Palette.Bone)
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        OutlinedTextField(d.title, { onChange(d.copy(title = it)) }, singleLine = true, textStyle = text,
            label = { Text("title") }, placeholder = { Text("GitHub", color = Palette.Ash) }, modifier = Modifier.fillMaxWidth())
        OutlinedTextField(d.start, { onChange(d.copy(start = it)) }, singleLine = true, textStyle = text,
            label = { Text("first, yyyy-mm-dd hh:mm") }, modifier = Modifier.fillMaxWidth())
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            listOf("" to "once", "daily" to "daily", "weekly" to "weekly", "monthly" to "monthly", "yearly" to "yearly").forEach { (f, label) ->
                val on = d.freq == f
                Text(label, style = MaterialTheme.typography.labelSmall, color = if (on) Palette.Phosphor else Palette.Ash,
                    modifier = Modifier.border(1.dp, if (on) Palette.Phosphor else Palette.Line, RoundedCornerShape(10.dp))
                        .clickable { onChange(d.copy(freq = f)) }.padding(horizontal = 10.dp, vertical = 6.dp))
            }
        }
        if (d.freq.isNotEmpty()) Row(verticalAlignment = Alignment.CenterVertically) {
            Text("every", style = MaterialTheme.typography.labelSmall, color = Palette.Ash)
            OutlinedTextField(d.interval.toString(), { v -> onChange(d.copy(interval = v.filter(Char::isDigit).toIntOrNull() ?: 1)) },
                singleLine = true, textStyle = text, modifier = Modifier.padding(start = 8.dp).width(72.dp))
        }
        OutlinedTextField(d.checks, { onChange(d.copy(checks = it)) }, minLines = 2, textStyle = text,
            label = { Text("check (optional): commands, one a line") }, modifier = Modifier.fillMaxWidth())
        OutlinedTextField(d.prompt, { onChange(d.copy(prompt = it)) }, minLines = 4, textStyle = text,
            label = { Text("prompt: what it is asked when it runs") }, modifier = Modifier.fillMaxWidth())
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
            Text("CANCEL", style = MaterialTheme.typography.labelSmall, color = Palette.Ash,
                modifier = Modifier.clickable { onCancel() }.padding(horizontal = 12.dp, vertical = 8.dp))
            Text("SAVE", style = MaterialTheme.typography.labelSmall, color = Palette.Phosphor,
                modifier = Modifier.clickable { onSave() }.padding(horizontal = 12.dp, vertical = 8.dp))
        }
    }
}

/** One routine somewhere on the mesh, for the overview. */
data class RoutineAt(val host: String, val address: String, val mesh: String, val session: String, val routine: Routine)

/** The overview as a screen: every machine asked once, the routines by when they run next. */
@Composable
fun RoutinesScreen(hosts: List<AgentHost>, onOpen: (RoutineAt) -> Unit, onBack: () -> Unit) {
    val targets = androidx.compose.runtime.remember(hosts) { hosts.distinctBy { it.address } }
    var items by remember { mutableStateOf<List<RoutineAt>?>(null) }
    LaunchedEffect(targets) {
        val got = mutableListOf<RoutineAt>()
        kotlinx.coroutines.coroutineScope {
            targets.map { h ->
                async(Dispatchers.IO) {
                    runCatching { AgentClient(h.address).allRoutines() }.getOrDefault(emptyList())
                        .flatMap { (session, rs) -> rs.map { RoutineAt(h.name, h.address, h.mesh, session, it) } }
                }
            }.forEach { got += it.await() }
        }
        items = got.sortedBy { Routines.nextMs(it.routine).takeIf { ms -> ms > 0 } ?: Long.MAX_VALUE }
    }
    Column(
        Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(Modifier.padding(top = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("‹", style = MaterialTheme.typography.titleMedium, color = Palette.Phosphor,
                modifier = Modifier.clickable { onBack() }.padding(end = 12.dp))
            Text("AGENTS · ROUTINES", style = MaterialTheme.typography.labelSmall, color = Palette.Phosphor)
        }
        RoutinesOverview(items, onOpen)
    }
}

/** Every routine on every machine, by when it runs next; tapped, its session. */
@Composable
fun RoutinesOverview(items: List<RoutineAt>?, onOpen: (RoutineAt) -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        when {
            items == null -> Text("…", color = Palette.Ash)
            items.isEmpty() -> {
                Text("⏱ no routines yet", style = MaterialTheme.typography.titleSmall, color = Palette.Phosphor)
                Text("Open a session, then settings → routines → add: when it runs, an optional check (a command run first, " +
                    "without the model) and a prompt. Or ask the session to set one up.",
                    style = MaterialTheme.typography.bodySmall, color = Palette.Bone)
            }
            else -> items.forEach { it ->
                Column(Modifier.fillMaxWidth().border(1.dp, Palette.Line, RoundedCornerShape(8.dp)).clickable { onOpen(it) }.padding(10.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text("⏱ " + it.routine.title, style = MaterialTheme.typography.bodyMedium,
                            color = if (it.routine.enabled) Palette.Bone else Palette.Ash,
                            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                        Text(it.session + " · " + it.host, style = MaterialTheme.typography.labelSmall, color = Palette.Sky)
                    }
                    Text(Routines.whenText(it.routine) + " · " + Routines.nextText(it.routine),
                        style = MaterialTheme.typography.labelSmall, color = Palette.Ash)
                    Text("last: " + Routines.lastText(it.routine), style = MaterialTheme.typography.labelSmall, color = Palette.Ash,
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (it.routine.checksOff) Text("its check does not run until you save it",
                        style = MaterialTheme.typography.labelSmall, color = Palette.Amber)
                }
            }
        }
    }
}
