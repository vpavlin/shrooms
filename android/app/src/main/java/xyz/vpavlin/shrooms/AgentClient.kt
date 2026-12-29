package xyz.vpavlin.shrooms

import org.json.JSONObject
import java.io.BufferedReader
import java.io.InputStreamReader
import java.net.HttpURLConnection
import java.net.InetAddress
import java.net.URL

/**
 * The agent API of shrooms-agent on another device (docs/agents.md).
 *
 * Plain HTTP, and only ever to a mesh address: the traffic is inside the
 * WireGuard tunnel, which is what encrypts it and what decides who can reach
 * the agent at all. [AgentClient] refuses any other address, so the cleartext
 * this app is allowed (res/xml/network_security_config.xml) can only ever go
 * through the mesh.
 */
const val AGENT_PORT = 7387

data class AgentSession(
    val name: String,
    val dir: String,
    /** idle, working, or waiting — a permission prompt needs an answer. */
    val state: String,
    val pending: Int,
    val running: Boolean,
    val lastSeq: Long,
    /** When the last event happened, epoch millis; 0 if never. */
    val lastTime: Long = 0,
    /** The owner's goal its current turn runs under, "" for none (ADR-096). */
    val goal: String = "",
    val autoApprove: Boolean = false,
    /** Tokens of the model's context the conversation fills, and of how many. */
    val contextUsed: Long = 0,
    val contextWindow: Long = 0,
    /** The start of the last thing the model said. */
    val preview: String = "",
    /** The model the conversation runs on, as its harness names it. */
    val model: String = "",
    /** What runs it: "claude", "pi", … and whether it ever asks before using tools. */
    val harness: String = "claude",
    val approves: Boolean = true,
    /** Listed first, above every machine's others; kept on the agent. */
    val starred: Boolean = false,
    /** Turns that have ended, as the agent counts them; -1 from an agent too old to. */
    val turns: Long = -1,
    /** A2A tasks it has open, and of them those that stalled after the reminders. */
    val tasksOpen: Int = 0,
    val tasksStalled: Int = 0,
    /** The container it runs in (docs/agents-in-cages.md); null when it is not caged. */
    val cage: SessionCage? = null,
    /** Why it cannot work now for want of quota, and until when (epoch millis, 0 unknown); null when it can. */
    val limited: Limited? = null,
    /** Whether it takes tasks from every caged agent (ADR-044). */
    val acceptCaged: Boolean = false,
    /** The caged agents it takes tasks from by name: a session, or a whole machine (ADR-070). */
    val acceptCagedFrom: List<String> = emptyList(),
    /** Whether other agents may start it on a fresh conversation with a task (ADR-072). */
    val freshByAgents: Boolean = false,
    /** What a message sent while it works does: "steer" or "queue"; "" where its harness cannot steer (ADR-097). */
    val whileWorking: String = "",
    /** Tasks from other caged agents, held until the owner allows or declines them. */
    val taskRequests: List<TaskRequest> = emptyList(),
    /** Who it takes files from: MACHINE/SESSION, or a whole machine (ADR-048). */
    val acceptFilesFrom: List<String> = emptyList(),
    /** Senders refused lately, for the app to offer to allow. */
    val fileRequests: List<FileRequest> = emptyList(),
    /** The meshes it is there for, by its machine's labels; empty is every one (ADR-049). */
    val meshes: List<String> = emptyList(),
    /** The model chosen for it; "" for its harness's default on its machine. */
    val modelSetting: String = "",
    /** How fast its model wrote in its last turn, output tokens a second; 0 when not known. */
    val tokensPerSecond: Double = 0.0,
    /** What it is good at, and what it may do without asking: as its owner set them (ADR-063). */
    val skills: List<Skill> = emptyList(),
    val responsibilities: List<String> = emptyList(),
    /**
     * Where it is reached, when not at its machine's address as shown: under
     * "all", a session there only for another of the machine's meshes (onMesh).
     */
    val at: String = "",
    val atMesh: String = "",
)

/** One thing a session is good at, as A2A's AgentSkill (ADR-063). */
data class Skill(val name: String, val description: String = "", val tags: List<String> = emptyList())

/**
 * Skills as lines, "Name: what it means #tag #tag", one each; the same lines
 * Basecamp writes (Main.qml, skillsText). Pure, for the tests.
 */
fun skillsText(skills: List<Skill>): String = skills.joinToString("\n") { k ->
    k.name + (if (k.description.isNotEmpty()) ": ${k.description}" else "") + k.tags.joinToString("") { " #$it" }
}

fun parseSkills(text: String): List<Skill> = text.lines().mapNotNull { raw ->
    val tags = mutableListOf<String>()
    val line = Regex("""(^|\s)#([^\s#]+)""").replace(raw) { tags += it.groupValues[2].lowercase(); "" }.trim()
    if (line.isEmpty()) return@mapNotNull null
    val c = line.indexOf(':')
    val name = (if (c > 0) line.substring(0, c) else line).trim()
    if (name.isEmpty()) null else Skill(name, if (c > 0) line.substring(c + 1).trim() else "", tags)
}

/** Whether the agent kept what was sent: one from before skills answers without them. */
fun rolesKept(skills: Int, duties: Int, got: JSONObject): Boolean =
    (skills == 0 || (got.optJSONArray("skills")?.length() ?: 0) > 0) &&
        (duties == 0 || (got.optJSONArray("responsibilities")?.length() ?: 0) > 0)

fun parseDuties(text: String): List<String> = text.lines().map { it.trim() }.filter { it.isNotEmpty() }

/** A sender a session refused files from, and what it tried to send. */
data class FileRequest(val from: String, val name: String, val size: Long)

/** A task a caged agent gave, held for the owner (ADR-070). */
data class TaskRequest(val task: String, val from: String, val title: String)

/** A file another agent sent a session (ADR-048). */
data class DroppedFile(val from: String, val name: String, val path: String, val size: Long, val time: Long)

/** A session out of quota: the plan's limit reached, or its key's allowance spent (the agent's `limited`). */
data class Limited(val reason: String, val until: Long = 0) {
    /** The tag by its name, as in Basecamp: "QUOTA · back 14:20". */
    fun label(now: Long = System.currentTimeMillis()): String =
        "QUOTA" + if (until > 0) " · back " + quotaClock(until, now) else ""

    companion object {
        fun parse(o: JSONObject?): Limited? = o?.let { Limited(it.optString("reason"), AgentClient.parseTime(it.optString("until"))) }
    }
}

/** HH:mm today, "d.M. HH:mm" another day. */
fun quotaClock(ms: Long, now: Long): String {
    val z = java.time.ZoneId.systemDefault()
    val t = java.time.Instant.ofEpochMilli(ms).atZone(z)
    val hm = "%02d:%02d".format(t.hour, t.minute)
    return if (t.toLocalDate() == java.time.Instant.ofEpochMilli(now).atZone(z).toLocalDate()) hm else "${t.dayOfMonth}.${t.monthValue}. $hm"
}

/** A cage: its image, and whether it has the machine's nix, the owner's GitHub login and the shared folder. */
data class SessionCage(
    val image: String, val nix: Boolean = false, val github: Boolean = false,
    /** Sealed (ADR-045): for code nobody vouches for; results in [outbox] on the machine. */
    val sealed: Boolean = false, val outbox: String = "",
    /** The shared folder (ADR-057), at /shared; never for a sealed cage. */
    val shared: Boolean = false,
    /** Its own memory and CPUs, "" for the machine's, which follow. */
    val memory: String = "", val cpus: String = "",
    val machineMemory: String = "", val machineCpus: String = "",
) {
    fun json(): JSONObject = JSONObject().apply {
        if (image.isNotEmpty()) put("image", image)
        // Sealed: none of the options that widen a cage.
        if (sealed) { put("sealed", true); return@apply }
        if (nix) put("nix", true)
        if (github) put("github", true)
        if (shared) put("shared", true)
    }

    companion object {
        fun parse(o: JSONObject?): SessionCage? = o?.let {
            // The list names the folder's volume; a note says true.
            SessionCage(it.optString("image"), it.optBoolean("nix"), it.optBoolean("github"), it.optBoolean("sealed"), it.optString("outbox"),
                shared = it.opt("shared").let { v -> v == true || (v is String && v.isNotEmpty()) },
                memory = it.optString("memory"), cpus = it.optString("cpus"),
                machineMemory = it.optString("machine_memory"), machineCpus = it.optString("machine_cpus"))
        }
    }
}

/** A coding agent a machine can run sessions of (GET /v1/harnesses). */
data class Harness(val name: String, val title: String, val approves: Boolean)

/** Whether a machine can cage sessions (GET /v1/harnesses' "cage"): it has podman, and the image is ready, being built, or failed to build. */
data class CageOffer(
    val image: String, val ready: Boolean, val building: Boolean, val error: String,
    /** The images offered, the machine's first; and whether it has nix to give. */
    val images: List<String> = listOf(image), val nix: Boolean = false,
    /** Whether the machine has a token of its own for sealed cages. */
    val sealed: Boolean = false,
    /** Whether it offers the shared folder (ADR-057), and where a cage sees it. */
    val shared: Boolean = false, val sharedIn: String = "/shared",
)

/** What "+ session" offers on a machine: its harnesses, a cage if it has podman, and its Claude Code login (null from an agent too old to say). */
data class SessionOffer(val harnesses: List<Harness>, val cage: CageOffer?, val claudeLogin: ClaudeLogin? = null)

/**
 * A machine's Claude Code login (GET /v1/claude/login, ADR-081): the
 * machine's, not a session's. [flow] is a login started from an app.
 */
data class ClaudeLogin(val loggedIn: Boolean, val method: String = "", val email: String = "", val error: String = "", val flow: LoginFlow? = null) {
    /** Not logged in, and that was read, not a failure to read it. */
    val needed get() = !loggedIn && error.isEmpty()

    companion object {
        fun parse(o: JSONObject): ClaudeLogin = ClaudeLogin(o.optBoolean("logged_in"), o.optString("method"), o.optString("email"),
            o.optString("error"), o.optJSONObject("flow")?.let { LoginFlow.parse(it) })
    }
}

/** One `claude auth login` the agent runs: "waiting" for the code, "checking", "done" or "failed". */
data class LoginFlow(val id: String, val url: String, val state: String, val error: String = "") {
    companion object {
        fun parse(o: JSONObject) = LoginFlow(o.optString("id"), o.optString("url"), o.optString("state"), o.optString("error"))
    }
}

/** Claude Code alone: what an agent too old to list its harnesses runs. */
val claudeOnly = listOf(Harness("claude", "Claude Code", true))

/**
 * A Claude Code conversation on an agent's machine — one started in a
 * terminal, say — that a session can take over. [terminals] are claude
 * processes open in the same directory: one may hold it, and two writers on
 * one conversation split it.
 */
data class Conversation(
    val id: String,
    val dir: String,
    val modified: Long,
    val lastUser: String,
    val lastAssistant: String,
    val adoptedBy: String,
    val terminals: List<Pair<Int, String>>,
)

/** A line of the conversation from before the agent had it (the transcript). */
data class Earlier(val time: Long, val role: String, val text: String)

/**
 * A turn that matched a search. [seq] is the event to jump to; 0 when it was
 * said before the agent had the conversation, and then [text] is all of it.
 */
data class Found(val seq: Long, val time: Long, val role: String, val snippet: String, val text: String)

data class AgentEvent(
    val seq: Long,
    /** claude, message, answer or stopped. */
    val kind: String,
    val by: String,
    val data: JSONObject,
    /** Epoch millis. */
    val time: Long = 0,
)

class AgentClient(private val address: String) {
    private val base: String

    init {
        require(isMeshAddress(address)) { "$address is not a mesh address" }
        base = if (address.contains(':')) "http://[$address]:$AGENT_PORT" else "http://$address:$AGENT_PORT"
    }

    fun sessions(timeoutMs: Int = 4000): List<AgentSession> {
        val raw = request("GET", "/v1/sessions", null, timeoutMs)
        val o = JSONObject(raw)
        // Where the machine's subscription stands comes with the list, kept
        // for the at-a-glance usage link (PlanLive).
        runCatching { PlanLive.note(address, UsageView.parseLimits("", raw)) }
        val a = o.optJSONArray("sessions") ?: return emptyList()
        return (0 until a.length()).map { i ->
            val s = a.getJSONObject(i)
            AgentSession(
                name = s.optString("name"),
                dir = s.optString("dir"),
                state = s.optString("state"),
                pending = s.optInt("pending"),
                running = s.optBoolean("running"),
                lastSeq = s.optLong("last_seq"),
                lastTime = parseTime(s.optString("last_time")),
                autoApprove = s.optBoolean("auto_approve"),
                contextUsed = s.optLong("context_used"),
                contextWindow = s.optLong("context_window"),
                preview = s.optString("preview"),
                model = s.optString("model"),
                harness = s.optString("harness").ifEmpty { "claude" },
                // An agent from before harnesses has no caps, and is Claude Code.
                approves = s.optJSONObject("caps")?.optBoolean("approve") ?: true,
                starred = s.optBoolean("starred"),
                turns = s.optLong("turns", -1),
                tasksOpen = s.optInt("tasks_open"),
                tasksStalled = s.optInt("tasks_stalled"),
                cage = SessionCage.parse(s.optJSONObject("cage")),
                limited = Limited.parse(s.optJSONObject("limited")),
                acceptCaged = s.optBoolean("accept_caged"),
                freshByAgents = s.optBoolean("fresh_by_agents"),
                whileWorking = s.optString("while_working"),
                goal = s.optString("goal"),
                acceptFilesFrom = s.optJSONArray("accept_files_from")?.let { a -> (0 until a.length()).map { a.getString(it) } }.orEmpty(),
                acceptCagedFrom = s.optJSONArray("accept_caged_from")?.let { a -> (0 until a.length()).map { a.getString(it) } }.orEmpty(),
                taskRequests = s.optJSONArray("task_requests")?.let { a ->
                    (0 until a.length()).map { val t = a.getJSONObject(it); TaskRequest(t.optString("task"), t.optString("from"), t.optString("title")) }
                }.orEmpty(),
                meshes = s.optJSONArray("meshes")?.let { a -> (0 until a.length()).map { a.getString(it) } }.orEmpty(),
                modelSetting = s.optString("model_setting"),
                tokensPerSecond = s.optDouble("tokens_per_second", 0.0),
                skills = s.optJSONArray("skills")?.let { a -> (0 until a.length()).map { val k = a.getJSONObject(it)
                    Skill(k.optString("name"), k.optString("description"),
                        k.optJSONArray("tags")?.let { t -> (0 until t.length()).map { t.getString(it) } }.orEmpty()) } }.orEmpty(),
                responsibilities = s.optJSONArray("responsibilities")?.let { a -> (0 until a.length()).map { a.getString(it) } }.orEmpty(),
                fileRequests = s.optJSONArray("file_requests")?.let { a ->
                    (0 until a.length()).map { val f = a.getJSONObject(it); FileRequest(f.optString("from"), f.optString("name"), f.optLong("size")) }
                }.orEmpty(),
            )
        }
    }

    fun create(name: String, dir: String, autoApprove: Boolean = false, harness: String = "claude", cage: SessionCage? = null) {
        request("POST", "/v1/sessions", sessionBody(JSONObject().put("name", name).put("dir", dir)
            .put("auto_approve", autoApprove).put("harness", harness), cage))
    }

    /** Moves a session into a cage, changes it, or (null) takes it out: from its next message. */
    fun setCage(session: String, cage: SessionCage?) {
        request("POST", "/v1/sessions/${enc(session)}/cage", cageBody(cage))
    }

    /** The harnesses this machine runs, Claude Code first. */
    fun harnesses(): List<Harness> = offer().harnesses

    /** This machine's Claude Code login, and a login in progress. */
    fun claudeLogin(): ClaudeLogin = ClaudeLogin.parse(JSONObject(request("GET", "/v1/claude/login", null)))

    /** Starts `claude auth login` there: the flow, with the URL to sign in at. */
    fun startClaudeLogin(): LoginFlow = LoginFlow.parse(JSONObject(request("POST", "/v1/claude/login", "", timeoutMs = 30_000)))

    /** Hands the sign-in page's code to the waiting login; it is "checking" until claudeLogin() says otherwise. */
    fun claudeLoginCode(id: String, code: String): ClaudeLogin {
        val o = JSONObject(request("POST", "/v1/claude/login/${enc(id)}/code", JSONObject().put("code", code.trim()).toString()))
        return ClaudeLogin.parse(o.optJSONObject("login") ?: JSONObject()).copy(flow = o.optJSONObject("flow")?.let { LoginFlow.parse(it) })
    }

    /** Gives up on a login in progress. */
    fun cancelClaudeLogin() {
        request("DELETE", "/v1/claude/login", null)
    }

    /** The harnesses this machine runs, and whether it can cage a session. */
    fun offer(): SessionOffer =
        runCatching { parseOffer(request("GET", "/v1/harnesses", null)) }.getOrDefault(SessionOffer(claudeOnly, null))

    /** What the model did, per day, session, device and model (UsageView.parse); since a local date or "". */
    fun usage(since: String): String =
        // Long: a machine's first count reads every log it has.
        request("GET", "/v1/usage" + if (since.isEmpty()) "" else "?since=" + enc(since), null, 30_000)

    /** The machine's Claude Code conversations, newest first. */
    fun conversations(limit: Int = 15): List<Conversation> {
        val a = JSONObject(request("GET", "/v1/conversations?limit=$limit", null)).optJSONArray("conversations")
            ?: return emptyList()
        return (0 until a.length()).map { i ->
            val o = a.getJSONObject(i)
            val ts = o.optJSONArray("terminals")
            Conversation(
                id = o.optString("id"), dir = o.optString("dir"), modified = parseTime(o.optString("modified")),
                lastUser = o.optString("last_user"), lastAssistant = o.optString("last_assistant"),
                adoptedBy = o.optString("adopted_by"),
                terminals = (0 until (ts?.length() ?: 0)).map { j ->
                    val t = ts!!.getJSONObject(j)
                    t.optInt("pid") to t.optString("tmux").ifEmpty { "pid " + t.optInt("pid") }
                },
            )
        }
    }

    /** A session continuing a conversation, in the directory it ran in. */
    fun takeOver(name: String, conversation: String, autoApprove: Boolean, cage: SessionCage? = null) {
        request("POST", "/v1/sessions", sessionBody(JSONObject().put("name", name).put("resume", conversation)
            .put("auto_approve", autoApprove), cage))
    }

    /** Ends a terminal's claude, so its conversation can be carried on here. */
    fun stopTerminal(pid: Int) {
        request("POST", "/v1/terminals/$pid/stop", null)
    }

    /** Whether a session asks before running things — the desktop's --dangerously-skip-permissions. */
    /** Stars a session, or unstars it: kept on the agent, so every device lists it first. */
    fun setStarred(session: String, on: Boolean) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("starred", on).toString())
    }

    /** Whether the session takes tasks from caged agents. */
    /** The model it runs on; "" goes back to its harness's default. The agent stops it to change it. */
    fun setModel(session: String, model: String) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("model", model).toString())
    }

    /** What it is for (ADR-063); only the owner's devices reach this. */
    fun setRoles(session: String, skills: List<Skill>, responsibilities: List<String>) {
        val sk = org.json.JSONArray(skills.map { JSONObject().put("name", it.name).put("description", it.description)
            .put("tags", org.json.JSONArray(it.tags)) })
        val got = JSONObject(request("POST", "/v1/sessions/${enc(session)}/settings",
            JSONObject().put("skills", sk).put("responsibilities", org.json.JSONArray(responsibilities)).toString()))
        // An agent from before ADR-063 takes the settings and drops what it
        // does not know: nothing comes back (laptop, 2026-10-19).
        if (!rolesKept(skills.size, responsibilities.size, got))
            throw IllegalStateException("this machine's agent is too old to keep skills: update it, then set them again")
    }

    /** A caged session's memory and CPUs, "" for the machine's: set on its cage where it is. */
    fun setCageLimits(session: String, memory: String, cpus: String): SessionCage? =
        SessionCage.parse(JSONObject(request("POST", "/v1/sessions/${enc(session)}/cage/limits",
            JSONObject().put("memory", memory).put("cpus", cpus).toString())).optJSONObject("cage"))

    fun setAcceptCaged(session: String, on: Boolean) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("accept_caged", on).toString())
    }

    /** The caged agents the session takes tasks from by name: the whole list. Their held tasks start. */
    fun setAcceptCagedFrom(session: String, from: List<String>) {
        request("POST", "/v1/sessions/${enc(session)}/settings",
            JSONObject().put("accept_caged_from", org.json.JSONArray(from)).toString())
    }

    /** Rejects the tasks held from one caged agent, without allowing or denying it. */
    fun declineTasksFrom(session: String, from: String) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("decline_tasks_from", from).toString())
    }

    /** Who the session takes files from: the whole list. */
    fun setAcceptFiles(session: String, from: List<String>) {
        request("POST", "/v1/sessions/${enc(session)}/settings",
            JSONObject().put("accept_files_from", org.json.JSONArray(from)).toString())
    }

    /** The machine's meshes, by its labels: what a session may be limited to. */
    fun meshes(): List<String> {
        val a = JSONObject(request("GET", "/v1/meshes", null)).optJSONArray("meshes") ?: return emptyList()
        return (0 until a.length()).map { a.getString(it) }
    }

    /** The meshes a session is there for; empty is every one. */
    fun setMeshes(session: String, meshes: List<String>) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("meshes", org.json.JSONArray(meshes)).toString())
    }

    /** Sets a refused sender's request aside, without allowing it. */
    fun ignoreFileRequest(session: String, from: String) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("ignore_file_request", from).toString())
    }

    /** The files other agents sent the session, newest first. */
    fun dropped(session: String): List<DroppedFile> {
        val a = JSONObject(request("GET", "/v1/sessions/${enc(session)}/drop", null)).optJSONArray("files") ?: return emptyList()
        return (0 until a.length()).map {
            val f = a.getJSONObject(it)
            DroppedFile(f.optString("from"), f.optString("name"), f.optString("path"), f.optLong("size"), parseTime(f.optString("time")))
        }
    }

    /** Sends a sealed session's whole outbox, packed by its machine's agent, to MACHINE/SESSION. */
    fun sendOutbox(session: String, to: String): String =
        JSONObject(request("POST", "/v1/sessions/${enc(session)}/outbox/send", JSONObject().put("to", to).toString(), 360_000))
            .optString("result")

    /** The goals this machine's sessions lead (ADR-096), archived ones too. */
    fun goals(): List<Goal> = Goal.list(JSONObject(request("GET", "/v1/goals", null)).optJSONArray("goals"))

    /** The owner's word on a goal: take it on, confirm it done, reopen, decline. */
    fun setGoalState(id: String, state: String, summary: String = "") {
        request("POST", "/v1/goals/${enc(id)}/state", JSONObject().put("state", state).put("summary", summary).toString())
    }

    fun archiveGoal(id: String, on: Boolean) {
        request("POST", "/v1/goals/${enc(id)}/archive", JSONObject().put("archived", on).toString())
    }

    /** A session's routines (ADR-099), and why none runs, if none does. */
    fun routines(session: String): Pair<List<Routine>, String> {
        val o = JSONObject(request("GET", "/v1/sessions/${enc(session)}/schedule", null))
        return Routine.list(o.optJSONArray("routines")) to o.optString("paused")
    }

    /** Every visible session's routines on this machine: session name → its routines. */
    fun allRoutines(): List<Pair<String, List<Routine>>> {
        val a = JSONObject(request("GET", "/v1/schedule", null)).optJSONArray("sessions") ?: return emptyList()
        return (0 until a.length()).map { a.getJSONObject(it) }.map { it.optString("session") to Routine.list(it.optJSONArray("routines")) }
    }

    /** Adds a routine (id empty) or changes one; written by the owner, so its checks run. */
    fun saveRoutine(session: String, r: RoutineDraft): String {
        val o = JSONObject().put("title", r.title.trim()).put("start", r.start).put("freq", r.freq)
            .put("interval", r.interval.coerceAtLeast(1)).put("checks", r.checks).put("prompt", r.prompt).put("enabled", r.enabled)
        if (r.id.isNotEmpty()) o.put("id", r.id)
        return JSONObject(request("POST", "/v1/sessions/${enc(session)}/schedule", o.toString())).optString("id")
    }

    /** Runs a routine now, whatever its check prints; its one-line result. */
    fun runRoutineNow(session: String, id: String): String =
        JSONObject(request("POST", "/v1/sessions/${enc(session)}/schedule/${enc(id)}/run", "")).optString("result")

    fun removeRoutine(session: String, id: String) {
        request("DELETE", "/v1/sessions/${enc(session)}/schedule/${enc(id)}", null)
    }

    fun removeDropped(session: String, from: String, file: String) {
        request("DELETE", "/v1/sessions/${enc(session)}/drop?from=${enc(from)}&file=${enc(file)}", null)
    }

    fun setAutoApprove(session: String, on: Boolean) {
        // POST rather than PATCH: HttpURLConnection refuses PATCH outright.
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("auto_approve", on).toString())
    }

    /** The last [limit] exchanges before the agent had the conversation, oldest first. */
    fun history(session: String, limit: Int = 30): List<Earlier> {
        val a = JSONObject(request("GET", "/v1/sessions/${enc(session)}/history?limit=$limit", null))
            .optJSONArray("history") ?: return emptyList()
        return (0 until a.length()).map { i ->
            val o = a.getJSONObject(i)
            Earlier(parseTime(o.optString("time")), o.optString("role"), o.optString("text"))
        }
    }

    /** Turns of the whole conversation containing [q], newest first. */
    fun search(session: String, q: String, limit: Int = 100): List<Found> {
        val a = JSONObject(request("GET", "/v1/sessions/${enc(session)}/search?q=${enc(q)}&limit=$limit", null))
            .optJSONArray("found") ?: return emptyList()
        return (0 until a.length()).map { i ->
            val o = a.getJSONObject(i)
            Found(o.optLong("seq"), parseTime(o.optString("time")), o.optString("role"),
                o.optString("snippet"), o.optString("text"))
        }
    }

    /**
     * The A2A tasks this machine's sessions were given (AgentTasks), as a list
     * shows them: brief=1, each request and latest word cut to what a row and
     * TaskCache keep. The whole list carried every task's full conversation:
     * 290 KB from a busy laptop, fetched every few seconds, drained a phone
     * (2026-11-09). An agent older than brief=1 ignores it and sends it all.
     */
    fun tasks(timeoutMs: Int = 4000): List<AgentTask> {
        val a = JSONObject(request("GET", "/v1/tasks?brief=1", null, timeoutMs)).optJSONArray("tasks") ?: return emptyList()
        return (0 until a.length()).map { AgentTasks.parse(a.getJSONObject(it)) }
    }

    /** The asker has what it needed: AckTask, over the agent's /v1 door. */
    fun ack(id: String) {
        request("POST", "/v1/tasks/${enc(id).replace("%3A", ":")}/ack", "")
    }

    /** Answers a task waiting on its asker, in the asker's place. */
    fun answer(id: String, text: String) {
        request("POST", "/v1/tasks/${enc(id).replace("%3A", ":")}/answer", JSONObject().put("text", text).toString())
    }

    /** Sends a task's asker its note again. */
    fun nudge(id: String) {
        request("POST", "/v1/tasks/${enc(id).replace("%3A", ":")}/nudge", "")
    }

    /** Calls a task off. */
    fun cancel(id: String) {
        request("POST", "/v1/tasks/${enc(id).replace("%3A", ":")}/cancel", "")
    }

    fun remove(name: String) {
        request("DELETE", "/v1/sessions/${enc(name)}", null)
    }

    /**
     * Sends a turn. [id] is the outbox's, which makes sending it again
     * harmless: the agent takes an id once (a repeat answers "duplicate").
     */
    fun send(session: String, text: String, id: String = "") {
        val body = JSONObject().put("text", text)
        if (id.isNotEmpty()) body.put("id", id)
        request("POST", "/v1/sessions/${enc(session)}/messages", body.toString())
    }

    /**
     * Sends a voice note as a turn: the agent keeps it, transcribes it on its
     * machine and sends what was said — nothing comes back to read first.
     */
    fun voice(session: String, name: String, bytes: ByteArray, id: String) {
        val c = open("POST", "/v1/sessions/${enc(session)}/voice?name=${enc(name)}&id=${enc(id)}", 120_000)
        try {
            c.doOutput = true
            c.setRequestProperty("Content-Type", "audio/mp4")
            c.setFixedLengthStreamingMode(bytes.size)
            c.outputStream.use { it.write(bytes) }
            if (c.responseCode / 100 != 2) throw AgentError(errorOf(c))
        } finally {
            c.disconnect()
        }
    }

    /** Transcribes a voice note that failed again, from the recording the agent kept. */
    fun retryVoice(session: String, id: String) {
        request("POST", "/v1/sessions/${enc(session)}/voice/${enc(id)}/retry", "")
    }

    /** Answers a prompt; for a question, [answers] maps each question to its answer. */
    fun answer(session: String, prompt: String, allow: Boolean, message: String = "", answers: Map<String, String>? = null) {
        val body = JSONObject().put("allow", allow).put("message", message)
        if (answers != null) body.put("answers", JSONObject(answers as Map<*, *>))
        request("POST", "/v1/sessions/${enc(session)}/prompts/${enc(prompt)}", body.toString())
    }

    /**
     * Sends a file to the agent's machine and returns where it was kept, for
     * the next message to name. The agent picks the path; the name only says
     * what the file was.
     */
    fun upload(session: String, name: String, bytes: ByteArray): String {
        val c = open("POST", "/v1/sessions/${enc(session)}/files?name=${enc(name)}", 60_000)
        try {
            c.doOutput = true
            c.setRequestProperty("Content-Type", "application/octet-stream")
            c.setFixedLengthStreamingMode(bytes.size)
            c.outputStream.use { it.write(bytes) }
            if (c.responseCode / 100 != 2) throw AgentError(errorOf(c))
            return JSONObject(c.inputStream.bufferedReader().use { it.readText() }).optString("path")
        } finally {
            c.disconnect()
        }
    }

    /**
     * Sends a voice note and returns its text, transcribed on the agent's
     * machine, which detects the language. Long timeout: a minute of speech
     * takes the model a while.
     */
    fun transcribe(session: String, name: String, bytes: ByteArray): String {
        val c = open("POST", "/v1/sessions/${enc(session)}/transcribe?name=${enc(name)}&lang=auto", 180_000)
        try {
            c.doOutput = true
            c.setRequestProperty("Content-Type", "audio/mp4")
            c.setFixedLengthStreamingMode(bytes.size)
            c.outputStream.use { it.write(bytes) }
            if (c.responseCode / 100 != 2) throw AgentError(errorOf(c))
            return JSONObject(c.inputStream.bufferedReader().use { it.readText() }).optString("text")
        } finally {
            c.disconnect()
        }
    }

    /** The mesh as the agent's machine sees it: (name, mesh, overlay address). */
    fun peers(): List<Triple<String, String, String>> = parsePeerList(request("GET", "/v1/peers", null, 4000))

    fun interrupt(session: String) {
        request("POST", "/v1/sessions/${enc(session)}/interrupt", null)
    }

    /** Gives the session another name; its history and process go with it. */
    fun rename(session: String, name: String) {
        request("POST", "/v1/sessions/${enc(session)}/rename", JSONObject().put("name", name).toString())
    }

    /**
     * Starts it on a fresh conversation (ADR-072): its name, cage, model and settings stay; a caged
     * session's working directory is cleared, its tools kept. Returns where the cleared files went, "" if none.
     */
    fun newConversation(session: String): String {
        val r = request("POST", "/v1/sessions/${enc(session)}/new", null)
        return runCatching { JSONObject(r).optString("archived") }.getOrDefault("")
    }

    /** Whether other agents may start it fresh with a task (ADR-072); only its owner sets this. */
    fun setFreshByAgents(session: String, on: Boolean) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("fresh_by_agents", on).toString())
    }

    /** What a message sent while it works does: "steer" (in at its next step) or "queue" (after its turn), ADR-097. */
    fun setWhileWorking(session: String, how: String) {
        request("POST", "/v1/sessions/${enc(session)}/settings", JSONObject().put("while_working", how).toString())
    }

    /** Ends the session's process, stuck or not, and starts it again on the same conversation. */
    fun restart(session: String) {
        request("POST", "/v1/sessions/${enc(session)}/restart", null)
    }

    /**
     * Follows a session's events after [after], calling [onEvent] for each, until
     * the connection ends or [stop] says so. Returns the last seq seen, so the
     * caller reconnects from there and loses nothing — the server keeps every
     * event, numbered.
     */
    fun follow(session: String, after: Long, stop: () -> Boolean, tail: Int = 0, onOpen: () -> Unit = {},
               onEvent: (AgentEvent) -> Unit): Long {
        var last = after
        // tail: on a first connection, only the last N events — a long
        // session's whole history is thousands, and replaying them is slow.
        val t = if (tail > 0 && after == 0L) "&tail=$tail" else ""
        val c = open("GET", "/v1/sessions/${enc(session)}/events?after=$after$t", 10_000)
        // The server sends a comment every 20 seconds; 60 without anything is a
        // dead connection, which on mobile data is the normal way they end.
        c.readTimeout = 60_000
        c.setRequestProperty("Accept", "text/event-stream")
        try {
            if (c.responseCode != 200) throw AgentError(errorOf(c))
            onOpen()
            BufferedReader(InputStreamReader(c.inputStream, Charsets.UTF_8)).use { r ->
                while (!stop()) {
                    val line = r.readLine() ?: break
                    if (!line.startsWith("data: ")) continue
                    val e = parseEvent(JSONObject(line.removePrefix("data: ")))
                    // Streamed text is live only and carries the last real
                    // event's number, so it is passed on without moving `last`.
                    if (e.kind == "partial") { onEvent(e); continue }
                    if (e.seq <= last) continue
                    last = e.seq
                    onEvent(e)
                    // Asked to stop by what it was just given: without
                    // waiting for the next line, which may be 20 s away.
                    if (stop()) break
                }
            }
        } finally {
            c.disconnect()
        }
        return last
    }

    /** One event of a session, whole, as the agent keeps it: for "read more" on one the phone's copy cut. */
    fun event(session: String, seq: Long): AgentEvent? {
        var got: AgentEvent? = null
        follow(session, seq - 1, stop = { got != null }) { e -> if (e.kind != "partial" && e.seq == seq) got = e }
        return got
    }

    private fun open(method: String, path: String, timeoutMs: Int): HttpURLConnection {
        val c = URL(base + path).openConnection() as HttpURLConnection
        c.requestMethod = method
        c.connectTimeout = timeoutMs
        c.readTimeout = timeoutMs
        return c
    }

    private fun request(method: String, path: String, body: String?, timeoutMs: Int = 15_000): String {
        val c = open(method, path, timeoutMs)
        try {
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/json")
                c.outputStream.use { it.write(body.toByteArray()) }
            }
            if (c.responseCode / 100 != 2) throw AgentError(errorOf(c))
            return c.inputStream.bufferedReader().use { it.readText() }
        } finally {
            c.disconnect()
        }
    }

    private fun errorOf(c: HttpURLConnection): String {
        val body = runCatching { c.errorStream?.bufferedReader()?.use { it.readText() } }.getOrNull()
        val msg = body?.let { runCatching { JSONObject(it).optString("error") }.getOrNull() }
        return msg?.takeIf { it.isNotEmpty() } ?: "HTTP ${c.responseCode}"
    }

    private fun enc(s: String) = java.net.URLEncoder.encode(s, "UTF-8").replace("+", "%20")

    companion object {
        private val ipv4 = Regex("""^\d{1,3}(\.\d{1,3}){3}$""")

        /**
         * Overlay addresses are ULA (fd00::/8, ADR: cryptographic addressing);
         * the IPv4 aliases are in 198.18.0.0/15 (ADR-021). Anything else is not
         * the mesh, and the cleartext allowance must never reach it.
         */
        fun isMeshAddress(address: String): Boolean {
            // Literals only. getByName on a name would resolve it, and a name
            // can resolve to anything; on a literal it parses and nothing more.
            val literal = address.contains(':') || ipv4.matches(address)
            if (!literal) return false
            val a = runCatching { InetAddress.getByName(address) }.getOrNull() ?: return false
            val b = a.address
            return when (b.size) {
                16 -> (b[0].toInt() and 0xff) == 0xfd
                4 -> (b[0].toInt() and 0xff) == 198 && ((b[1].toInt() and 0xff) == 18 || (b[1].toInt() and 0xff) == 19)
                else -> false
            }
        }

        fun parseEvent(o: JSONObject) = AgentEvent(
            seq = o.optLong("seq"),
            kind = o.optString("kind"),
            by = o.optString("by"),
            data = o.optJSONObject("data") ?: JSONObject(),
            time = parseTime(o.optString("time")),
        )

        /** RFC 3339 with up to nanoseconds, as Go writes it; 0 if absent or unreadable. */
        fun parseTime(s: String): Long = runCatching {
            if (s.isEmpty() || s.startsWith("0001-")) 0L
            else java.time.OffsetDateTime.parse(s).toInstant().toEpochMilli()
        }.getOrDefault(0L)
    }
}

class AgentError(message: String) : Exception(message)

/** What creating a session sends: [fields], and its [cage] if it is to have one. */
fun sessionBody(fields: JSONObject, cage: SessionCage?): String =
    (if (cage != null) fields.put("cage", cage.json()) else fields).toString()

/** What moving a session sends: its new cage, or null to take it out. */
fun cageBody(cage: SessionCage?): String = JSONObject().put("cage", cage?.json() ?: JSONObject.NULL).toString()

/** GET /v1/harnesses: the harnesses (Claude Code alone from an agent too old to list them) and the cage, if offered. */
fun parseOffer(raw: String): SessionOffer {
    val o = JSONObject(raw)
    val a = o.optJSONArray("harnesses")
    val hs = (0 until (a?.length() ?: 0)).map { i ->
        val h = a!!.getJSONObject(i)
        Harness(h.optString("name"), h.optString("title"), h.optJSONObject("caps")?.optBoolean("approve") ?: false)
    }.ifEmpty { claudeOnly }
    val c = o.optJSONObject("cage")?.takeIf { it.optBoolean("available") }
    return SessionOffer(hs, c?.let {
        val ims = it.optJSONArray("images")
        CageOffer(it.optString("image"), it.optBoolean("ready"), it.optBoolean("building"), it.optString("error"),
            (0 until (ims?.length() ?: 0)).map { i -> ims!!.getString(i) }.ifEmpty { listOf(it.optString("image")) },
            it.optBoolean("nix"), it.optBoolean("sealed"),
            it.optBoolean("shared"), it.optString("shared_in").ifEmpty { "/shared" })
    }, o.optJSONObject("claude_login")?.let { ClaudeLogin.parse(it) })
}

/**
 * An agent's /v1/peers: its machine's peers, and the machine itself on each of
 * its meshes ("self", from 0.53.4), so that a machine found on one mesh is
 * looked for on the others too. Mesh addresses only. Pure, for the tests.
 */
fun parsePeerList(json: String): List<Triple<String, String, String>> {
    val o = JSONObject(json)
    return listOf("peers", "self").flatMap { k ->
        val a = o.optJSONArray(k) ?: return@flatMap emptyList()
        (0 until a.length()).map { i ->
            val p = a.getJSONObject(i)
            Triple(p.optString("name"), p.optString("mesh"), p.optString("overlay"))
        }
    }.filter { AgentClient.isMeshAddress(it.third) }
}

/** One run of a routine: when, whether its checks saw something new, whether the model was woken. */
data class RoutineRun(val ran: String, val changed: Boolean, val woke: Boolean, val result: String)

/** A routine as its agent keeps it (ADR-099). */
data class Routine(
    val id: String, val title: String, val start: String, val freq: String, val interval: Int,
    val prompt: String, val checks: String, val enabled: Boolean, val next: String,
    val runs: List<RoutineRun>, val checksOff: Boolean,
) {
    companion object {
        fun list(a: org.json.JSONArray?): List<Routine> = if (a == null) emptyList() else (0 until a.length()).map { i ->
            val o = a.getJSONObject(i)
            val f = o.optJSONObject("fields") ?: JSONObject()
            val rec = o.optJSONObject("recur")
            val runs = o.optJSONArray("runs")
            Routine(o.optString("id"), o.optString("title"), o.optString("start"), rec?.optString("freq").orEmpty(),
                rec?.optInt("interval", 1) ?: 1, f.optString("prompt"), f.optString("checks"), f.optBoolean("enabled", true),
                o.optString("next"),
                if (runs == null) emptyList() else (0 until runs.length()).map { runs.getJSONObject(it) }
                    .map { RoutineRun(it.optString("ran"), it.optBoolean("changed"), it.optBoolean("woke"), it.optString("result")) },
                o.optBoolean("checks_off"))
        }
    }
}

/** A routine as written in the app: start is RFC 3339. */
data class RoutineDraft(
    val id: String = "", val title: String = "", val start: String = "", val freq: String = "daily", val interval: Int = 1,
    val checks: String = "", val prompt: String = "", val enabled: Boolean = true,
)
