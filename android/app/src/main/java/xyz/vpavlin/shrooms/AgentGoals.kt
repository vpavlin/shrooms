package xyz.vpavlin.shrooms

import androidx.activity.compose.BackHandler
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject

/** A status line on a goal, newest last. */
data class GoalLine(val at: Long, val by: String, val text: String)

/** A task the goal recorded as asked under it: MACHINE/SESSION:ID, and what it was asked from. */
data class GoalTaskRef(val ref: String, val parent: String)

/** An owner's request kept as a goal (ADR-096), as its lead's agent serves it. */
data class Goal(
    val id: String, val session: String, val title: String, val state: String,
    val why: String, val brief: String, val summary: String, val archived: Boolean,
    val updated: Long, val log: List<GoalLine>, val tasks: List<GoalTaskRef>,
) {
    companion object {
        fun list(a: JSONArray?): List<Goal> = if (a == null) emptyList() else (0 until a.length()).map { i ->
            val o = a.getJSONObject(i)
            val log = o.optJSONArray("log")
            val ts = o.optJSONArray("tasks")
            Goal(o.optString("id"), o.optString("session"), o.optString("title"), o.optString("state"),
                o.optString("why"), o.optString("brief"), o.optString("summary"), o.optBoolean("archived"),
                AgentClient.parseTime(o.optString("updated")),
                if (log == null) emptyList() else (0 until log.length()).map { log.getJSONObject(it) }
                    .map { GoalLine(AgentClient.parseTime(it.optString("at")), it.optString("by"), it.optString("text")) },
                if (ts == null) emptyList() else (0 until ts.length()).map { ts.getJSONObject(it) }
                    .map { GoalTaskRef(it.optString("ref"), it.optString("parent")) })
        }
    }
}

/**
 * The goals across every machine, worked out as Basecamp's Goals panel does
 * (basecamp-agents/Main.qml): what under a goal waits on the owner is derived
 * here, never said by an agent; the tree comes from each task's goal and
 * parent, and from what the goal recorded as asked under it.
 */
object Goals {
    /** One thing under a goal waiting on the owner, and the session it is in. */
    data class Wait(val what: String, val text: String, val host: AgentHost, val session: String)
    data class TreeNode(val depth: Int, val host: AgentHost, val task: AgentTask)
    data class Row(val host: AgentHost, val goal: Goal, val waiting: List<Wait>) {
        /** Asks something of the owner: proposed, said done, or something under it waits. */
        val asks get() = goal.state == "proposed" || goal.state == "proposed-done" || (goal.state != "done" && waiting.isNotEmpty())
    }

    private val BARE = setOf("working", "proposed-done", "proposed done", "done", "in progress")

    /** The tasks under a goal, wherever they run, with what each was asked from. */
    fun tasksOf(g: Goal, tasks: List<Pair<AgentHost, List<AgentTask>>>): List<Triple<AgentHost, AgentTask, String>> {
        val recorded = g.tasks.associate { it.ref to it.parent.ifEmpty { g.id } }
        return tasks.flatMap { (h, ts) ->
            ts.mapNotNull { t ->
                val full = h.name + "/" + t.id
                if (t.goal == g.id || full in recorded) Triple(h, t, t.parent.ifEmpty { recorded[full] ?: g.id }) else null
            }
        }
    }

    fun waiting(g: Goal, hosts: List<AgentHost>, tasks: List<Pair<AgentHost, List<AgentTask>>>): List<Wait> {
        val out = mutableListOf<Wait>()
        for ((h, t, _) in tasksOf(g, tasks)) when (t.state) {
            "auth-required" -> out += Wait("allow", "${t.from.ifEmpty { "an agent" }} asks ${t.session}: held for your leave", h, t.session)
            "input-required" -> out += Wait("answer", "${t.session} needs an answer: ${t.latest.take(160)}", h, t.session)
        }
        for (h in hosts.distinctBy { it.address }) for (s in h.sessions)
            if (s.goal == g.id && s.state == "waiting") out += Wait("approve", "${h.name}/${s.name} waits on a permission prompt", h, s.name)
        return out
    }

    /** Waiting on the owner first, then proposals, then by when they last moved. */
    fun rows(goals: List<Pair<AgentHost, Goal>>, hosts: List<AgentHost>, tasks: List<Pair<AgentHost, List<AgentTask>>>): List<Row> {
        val order = mapOf("proposed" to 1, "proposed-done" to 1, "working" to 2, "done" to 4)
        return goals.map { (h, g) -> Row(h, g, waiting(g, hosts, tasks)) }
            .sortedWith(compareBy<Row>({ if (it.goal.state != "done" && it.waiting.isNotEmpty()) 0 else order[it.goal.state] ?: 3 },
                { -it.goal.updated }))
    }

    /** What agents said, without bare state words; newest first. */
    fun updates(g: Goal): List<GoalLine> = g.log.filter {
        val t = it.text.trim()
        !t.startsWith("→ ") && t.lowercase().trimEnd('.') !in BARE
    }.takeLast(20).reversed()

    fun tree(g: Goal, tasks: List<Pair<AgentHost, List<AgentTask>>>): List<TreeNode> {
        val ts = tasksOf(g, tasks)
        val byParent = ts.groupBy { it.third }
        val out = mutableListOf<TreeNode>()
        val seen = mutableSetOf<String>()
        fun walk(parent: String, depth: Int) {
            for ((h, t, _) in byParent[parent].orEmpty()) {
                val full = h.name + "/" + t.id
                if (!seen.add(full)) continue
                out += TreeNode(depth, h, t)
                walk(full, depth + 1)
            }
        }
        walk(g.id, 0)
        // A task whose parent is not in the tree (an older agent dropped it): at the top, not lost.
        for ((h, t, _) in ts) if (seen.add(h.name + "/" + t.id)) out += TreeNode(0, h, t)
        return out
    }

    fun stateWord(s: String) = when (s) { "proposed" -> "asks to start"; "proposed-done" -> "done? confirm"; else -> s }

    fun tint(r: Row): Color = when { r.asks -> Palette.Amber; r.goal.state == "done" -> Palette.Ash; else -> Palette.Phosphor }

    fun taskTint(state: String): Color = when (state) {
        "completed" -> Palette.Ash
        "input-required", "auth-required" -> Palette.Amber
        "failed", "rejected" -> Palette.Rust
        else -> Palette.Phosphor
    }
}

/** How many things wait on the owner across the goals: for the count beside "goals". */
fun goalsWaitingCount(rows: List<Goals.Row>): Int = rows.filter { it.goal.state != "done" && !it.goal.archived }
    .sumOf { it.waiting.size + if (it.goal.state == "proposed" || it.goal.state == "proposed-done") 1 else 0 }

/**
 * The Goals view: every goal on every machine in three sections, and one
 * opened with its updates, what waits on the owner and its tree of tasks.
 * New goals are messages that start with "Goal:" (typed or spoken).
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun GoalsScreen(hosts: List<AgentHost>, onOpen: (AgentHost, String) -> Unit, onRows: (List<Goals.Row>) -> Unit, onBack: () -> Unit) {
    val targets = remember(hosts) { taskTargets(hosts) }
    var goals by remember { mutableStateOf<List<Pair<AgentHost, Goal>>?>(null) }
    var tasks by remember { mutableStateOf<List<Pair<AgentHost, List<AgentTask>>>>(emptyList()) }
    var open by remember { mutableStateOf("") }
    var showArchived by remember { mutableStateOf(false) }
    var doneOpen by remember { mutableStateOf(false) }
    var said by remember { mutableStateOf("") }
    var round by remember { mutableStateOf(0) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(targets, round) {
        while (isActive) {
            coroutineScope {
                val gs = targets.map { h -> async(Dispatchers.IO) { runCatching { AgentClient(h.address).goals().map { h to it } }.getOrNull() } }
                val ts = async { fetchTasks(targets) }
                goals = gs.awaitAll().filterNotNull().flatten()
                tasks = ts.await()
            }
            delay(8_000)
        }
    }
    val all = goals?.let { Goals.rows(it, hosts, tasks) }
    LaunchedEffect(all) { all?.let(onRows) }
    fun act(what: String, call: () -> Unit) {
        scope.launch {
            withContext(Dispatchers.IO) { runCatching(call) }
                .onSuccess { said = ""; round++ }
                .onFailure { said = "could not $what: ${it.message}" }
        }
    }
    val opened = all?.firstOrNull { it.goal.id == open }
    BackHandler { if (open.isNotEmpty()) open = "" else onBack() }
    Column(
        Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(Modifier.padding(top = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("‹", style = MaterialTheme.typography.titleMedium, color = Palette.Phosphor,
                modifier = Modifier.clickable { if (open.isNotEmpty()) open = "" else onBack() }.padding(end = 12.dp))
            Text("AGENTS · GOALS", style = MaterialTheme.typography.labelSmall, color = Palette.Phosphor, modifier = Modifier.weight(1f))
            val archivedN = all.orEmpty().count { it.goal.archived }
            if (open.isEmpty() && (archivedN > 0 || showArchived)) Text(if (showArchived) "← current" else "archived ($archivedN)",
                style = MaterialTheme.typography.labelSmall, color = Palette.Ash, modifier = Modifier.clickable { showArchived = !showArchived }.padding(6.dp))
        }
        if (said.isNotEmpty()) Text(said, style = MaterialTheme.typography.labelSmall, color = Palette.Rust)
        when {
            all == null -> Text("…", color = Palette.Ash)
            opened != null -> GoalDetail(opened, tasks, onOpen, ::act)
            else -> {
                val rows = all.filter { it.goal.archived == showArchived }
                if (rows.isEmpty()) {
                    Text(if (showArchived) "◆ no archived goals" else "◆ no goals yet", style = MaterialTheme.typography.titleSmall, color = Palette.Phosphor)
                    if (!showArchived) Text("In a session, start a message with \"Goal:\", typed or spoken. Follow it here: the tasks it leads to, " +
                        "the updates the agents post, and what waits on you.", style = MaterialTheme.typography.bodySmall, color = Palette.Bone)
                }
                val asks = rows.filter { it.asks }
                val working = rows.filter { !it.asks && it.goal.state != "done" }
                val done = rows.filter { !it.asks && it.goal.state == "done" }
                if (asks.isNotEmpty()) GoalHead("WAITING ON YOU")
                asks.forEach { GoalCard(it) { open = it.goal.id } }
                if (working.isNotEmpty()) GoalHead("IN PROGRESS")
                working.forEach { GoalCard(it) { open = it.goal.id } }
                if (done.isNotEmpty()) Row(verticalAlignment = Alignment.CenterVertically) {
                    GoalHead("DONE · ${done.size}")
                    Text(if (doneOpen || showArchived) "hide" else "show", style = MaterialTheme.typography.labelSmall, color = Palette.Ash,
                        modifier = Modifier.clickable { doneOpen = !doneOpen }.padding(start = 10.dp, top = 8.dp))
                }
                if (doneOpen || showArchived) done.forEach { GoalCard(it) { open = it.goal.id } }
            }
        }
    }
}

@Composable
private fun GoalHead(text: String) {
    Text(text, style = MaterialTheme.typography.labelSmall, color = Palette.Ash, modifier = Modifier.padding(top = 8.dp))
}

@Composable
private fun GoalCard(r: Goals.Row, onTap: () -> Unit) {
    val tint = Goals.tint(r)
    Column(Modifier.fillMaxWidth().border(1.dp, if (r.asks) Palette.Amber else Palette.Line, RoundedCornerShape(8.dp))
        .clickable { onTap() }.padding(10.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("◆ " + r.goal.title, style = MaterialTheme.typography.bodyMedium, color = Palette.Bone,
                maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
            Text(Goals.stateWord(r.goal.state), style = MaterialTheme.typography.labelSmall, color = tint)
        }
        Text("${r.goal.session} · ${r.host.name}" + if (r.goal.updated > 0) " · ${whenSaid(r.goal.updated)}" else "",
            style = MaterialTheme.typography.labelSmall, color = Palette.Sky)
        Goals.updates(r.goal).firstOrNull()?.let {
            Text(it.text, style = MaterialTheme.typography.bodySmall, color = Palette.Ash, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        if (r.waiting.isNotEmpty()) Text("▲ ${r.waiting.size} waiting on you", style = MaterialTheme.typography.labelSmall, color = Palette.Amber)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun GoalDetail(r: Goals.Row, tasks: List<Pair<AgentHost, List<AgentTask>>>, onOpen: (AgentHost, String) -> Unit,
                       act: (String, () -> Unit) -> Unit) {
    val g = r.goal
    val client = remember(r.host.address) { AgentClient(r.host.address) }
    Text("◆ " + g.title, style = MaterialTheme.typography.titleMedium, color = Palette.Bone)
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(Goals.stateWord(g.state), style = MaterialTheme.typography.labelMedium, color = Goals.tint(r))
        Text("  ·  led by ", style = MaterialTheme.typography.labelSmall, color = Palette.Ash)
        Text("${g.session} · ${r.host.name} ›", style = MaterialTheme.typography.labelSmall, color = Palette.Sky,
            modifier = Modifier.clickable { onOpen(r.host, g.session) })
    }
    if (g.why.isNotEmpty() && g.state == "proposed") Text("Why: " + g.why, style = MaterialTheme.typography.bodySmall, color = Palette.Bone)
    if (g.summary.isNotEmpty()) Text(g.summary, style = MaterialTheme.typography.bodySmall, color = Palette.Bone)
    // The owner's word, where one is asked for.
    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        @Composable fun pill(text: String, tint: Color, call: () -> Unit) = Text(text, style = MaterialTheme.typography.labelSmall, color = tint,
            modifier = Modifier.border(1.dp, tint, RoundedCornerShape(10.dp)).clickable { act("change it", call) }.padding(horizontal = 10.dp, vertical = 6.dp))
        when (g.state) {
            "proposed-done" -> { pill("✓ confirm done", Palette.Phosphor) { client.setGoalState(g.id, "done") }; pill("not yet", Palette.Ash) { client.setGoalState(g.id, "working") } }
            "proposed" -> { pill("take it on", Palette.Phosphor) { client.setGoalState(g.id, "working") }; pill("decline", Palette.Ash) { client.setGoalState(g.id, "done", "declined") } }
            "working" -> pill("close without finishing", Palette.Ash) { client.setGoalState(g.id, "done") }
            "done" -> {
                pill("reopen", Palette.Ash) { client.setGoalState(g.id, "working") }
                pill(if (g.archived) "unarchive" else "archive", Palette.Ash) { client.archiveGoal(g.id, !g.archived) }
            }
        }
    }
    if (r.waiting.isNotEmpty()) {
        GoalHead("WAITING ON YOU")
        r.waiting.forEach { w ->
            Text("▲ ${w.what}: ${w.text}", style = MaterialTheme.typography.bodySmall, color = Palette.Amber,
                modifier = Modifier.fillMaxWidth().clickable { onOpen(w.host, w.session) }.padding(vertical = 4.dp))
        }
    }
    val tree = Goals.tree(g, tasks)
    GoalHead("TASKS · ${tree.size}")
    if (tree.isEmpty()) Text("none yet", style = MaterialTheme.typography.bodySmall, color = Palette.Ash)
    tree.forEach { n ->
        Row(Modifier.fillMaxWidth().clickable { onOpen(n.host, n.task.session) }.padding(start = (n.depth * 14).dp, top = 3.dp, bottom = 3.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Text("● ", style = MaterialTheme.typography.labelSmall, color = Goals.taskTint(n.task.state))
            Column(Modifier.weight(1f)) {
                Text(n.task.asked.ifEmpty { n.task.request.take(80) }, style = MaterialTheme.typography.bodySmall, color = Palette.Bone,
                    maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text("${n.host.name}/${n.task.session} · ${n.task.state}", style = MaterialTheme.typography.labelSmall, color = Palette.Ash)
            }
        }
    }
    val ups = Goals.updates(g)
    GoalHead("UPDATES")
    if (ups.isEmpty()) Text("none yet", style = MaterialTheme.typography.bodySmall, color = Palette.Ash)
    ups.forEach { l ->
        Column(Modifier.padding(vertical = 3.dp)) {
            Text(l.text, style = MaterialTheme.typography.bodySmall, color = Palette.Bone)
            Text(listOf(l.by, if (l.at > 0) whenSaid(l.at) else "").filter { it.isNotEmpty() }.joinToString(" · "),
                style = MaterialTheme.typography.labelSmall, color = Palette.Ash)
        }
    }
    if (g.brief.isNotEmpty()) {
        GoalHead("WHAT YOU ASKED")
        Text(g.brief, style = MaterialTheme.typography.bodySmall, color = Palette.Ash)
    }
}
