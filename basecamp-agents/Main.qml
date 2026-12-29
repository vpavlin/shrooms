import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import QtQuick.Dialogs

// Shrooms Agents (docs/agents.md): the Claude Code sessions on the owner's
// machines, talked to over the shrooms mesh. What grows out of the mycelium —
// a module of its own beside the shrooms one, with a core of its own
// (shrooms_agents_core, ADR-084), which does all the networking: Basecamp's
// sandbox blocks it here. Until 2026-11-27 it shared the mesh's core.
Item {
    id: root
    width: 1280; height: 800

    // The shrooms palette: the same app family, the same meanings.
    readonly property color cVoid:     "#07090B"
    readonly property color cPanel:    "#0E1216"
    readonly property color cLine:     "#1C2229"
    readonly property color cAsh:      "#6B7680"
    readonly property color cBone:     "#D6DDE3"
    readonly property color cPhosphor: "#35F0A0"
    readonly property color cAmber:    "#F0B429"
    readonly property color cRust:     "#E05252"
    readonly property color cViolet:   "#9A7BFF"
    readonly property color cSky:        "#5AA9FF"
    readonly property color cBlossom:    "#FF6FB5"
    readonly property color cChartreuse: "#C8E64A"
    readonly property var meshTints: [cSky, cBlossom, cChartreuse, cAsh]

    readonly property real autoScale: Math.max(1.0, Math.min(1.45, root.width / 2000))
    property real uiNudge: 0
    readonly property real uiScale: Math.max(0.8, Math.min(2.2, autoScale + uiNudge))
    function fs(n) { return Math.round(n * root.uiScale) }
    function sz(n) { return Math.round(n * root.uiScale) }

    // Basecamp's bridge to the core module. A property, so a test harness can
    // hand the view a stand-in (test/AgentsHarness.qml).
    property var bridge: typeof logos !== "undefined" ? logos : null
    readonly property bool haveCore: !!bridge && !!bridge.callModule
    readonly property string coreName: "shrooms_agents_core"

    // Told by the core when something shown changed (agentChanged, core
    // 0.26): read at once, rather than polling fast to notice. Events are not
    // guaranteed to arrive in every host, so the poll stays as a safety net:
    // every 3 s once events have been seen, as before with a core that sends
    // none. Subscribed after the first paint: a call to the core during
    // construction freezes the view.
    property bool coreEvents: false
    property bool pumpQueued: false
    function subscribeCore() {
        if (bridge && bridge.onModuleEvent) bridge.onModuleEvent(root.coreName, "agentChanged")
    }
    function coreChanged(what) {
        root.coreEvents = true
        if (!agentOpen) return
        if (what === "events") {
            if (pumpQueued) return
            root.pumpQueued = true
            Qt.callLater(function() { root.pumpQueued = false; root.pumpAgent() })
        } else if (what === "jobs") Qt.callLater(root.readJobs)
        else if (what === "outbox") Qt.callLater(root.refreshOutbox)
    }
    Connections {
        target: root.bridge
        ignoreUnknownSignals: true
        function onModuleEventReceived(moduleName, eventName, data) {
            if (moduleName === root.coreName && eventName === "agentChanged")
                root.coreChanged(data && data.length ? String(data[0]) : "events")
        }
    }
    function callCore(method, args) {
        if (!haveCore) return ""
        try {
            return String(bridge.callModule(root.coreName, method, args || []))
        } catch (e) {
            return ""
        }
    }

    // ========================================================================
    // Other apps' requests for AI (ADR-084): Basecamp's ai.ask, ai.chat and
    // ai.session, answered with one of the owner's agents instead of a bare
    // model, so Fileverse's AI chat can search the web, read, and know where it
    // runs. The person picks the machine and the agent here; a new sealed one
    // (ADR-045: the internet and nothing of the machine's) is the default,
    // since a document can carry instructions and an agent can act on them.
    // ai.session answers with this module's core, which the asking app's core
    // then calls for each turn (ai-session/1); ai.ask and ai.chat are one turn,
    // followed here and answered whole.
    // ========================================================================
    property string aiReq: ""
    property string aiIntent: ""
    property var aiParams: ({})
    property string aiFrom: ""
    // "ask" (the page waits for the person), "working", "error"; "" for none.
    property string aiState: ""
    property string aiError: ""
    property var aiHost: null
    property var aiHostCage: null
    // Why the picked machine cannot be asked from here, or "".
    property string aiHostDown: ""
    // "sealed" for a new sealed session, or one of the machine's sessions.
    property string aiPick: ""
    property string aiSession: ""
    property string aiJob: ""
    property string aiStream: ""
    property string aiSince: "0"
    Connections {
        target: root.bridge
        ignoreUnknownSignals: true
        function onIntentRequested(requestId, intent, params, requesterName) {
            if (intent !== "ai.ask" && intent !== "ai.chat" && intent !== "ai.session") return
            root.aiStart(requestId, intent, params, requesterName)
        }
    }
    function aiStart(requestId, intent, params, from) {
        // One at a time: a second request is told so, not queued unseen.
        if (root.aiReq !== "") {
            try { bridge.respond(requestId, false, { message: "Shrooms Agents is answering another request" }, "failed") } catch (e) {}
            return
        }
        root.aiReq = String(requestId)
        root.aiIntent = intent
        root.aiParams = params || {}
        root.aiFrom = String(from || "An app")
        root.aiState = "ask"
        root.aiError = ""
        root.aiStream = ""
        root.aiHostPicked = false
        root.aiChooseHost(root.aiDefaultHost())
    }
    // This machine first; the request can come before any machine is found,
    // when Basecamp starts the view for it: then the first that is.
    function aiDefaultHost() {
        var hs = root.aiHosts()
        var here = hs.filter(function(h) { return root.isHere(h) })
        return here.length ? here[0] : (hs.length ? hs[0] : null)
    }
    // Machines answer one by one: until the person picks one, this machine
    // wins once it is found (pi5 answered first and stayed chosen, 2026-11-27).
    property bool aiHostPicked: false
    onAgentHostsChanged: {
        if (root.aiState !== "ask" || root.aiHostPicked) return
        var d = root.aiDefaultHost()
        if (d && (!root.aiHost || (root.isHere(d) && !root.isHere(root.aiHost)))) root.aiChooseHost(d)
    }
    // Each machine once, though it is found on every mesh it is on: this
    // machine's own socket first, then an address that answers. Picking the
    // first address found sent a turn from home down an office route that did
    // not work, and Fileverse got nothing back (2026-11-30).
    function aiHostRank(h) { return (h.address === "local" ? 0 : 2) + (root.hostReachable(h) ? 0 : 4) }
    function aiHosts() {
        var seen = {}, out = []
        root.agentHosts.forEach(function(h) {
            var i = seen[h.name]
            if (i === undefined) { seen[h.name] = out.length; out.push(h) }
            else if (root.aiHostRank(h) < root.aiHostRank(out[i])) out[i] = h
        })
        return out
    }
    // This machine is asked on its agent's socket: the agent refuses its own
    // mesh address (audit F-24), which the whole mesh's list names it by.
    function aiAddress(h) { return root.isHere(h) ? "local" : h.address }
    function aiChooseHost(h) {
        root.aiHost = h
        root.aiHostCage = null
        root.aiHostDown = ""
        root.aiPick = ""
        if (!h) return
        // After the page paints: a machine's answer can take a moment.
        Qt.callLater(function() {
            var r = unwrap(callCore("agentGet", [root.aiAddress(h), "/v1/harnesses"]))
            // By name: a host clicked in the list arrives as a copy, never the
            // same object, and its answer was thrown away (2026-11-27).
            if (!root.aiHost || root.aiHost.name !== h.name) return
            if (!r || r.error) {
                root.aiHostDown = (r && (r.detail || r.error)) ? String(r.detail || r.error) : "it does not answer"
                return
            }
            root.aiHostCage = (r && r.cage) ? r.cage : null
            if (root.aiPick === "" && r && r.cage && r.cage.sealed) root.aiPick = "sealed"
        })
    }
    function aiPickName() {
        if (root.aiPick === "sealed") return "a new sealed agent"
        return root.aiPick
    }
    function aiRespond(ok, data, err) {
        if (root.aiReq === "") return
        var rid = root.aiReq
        root.aiReq = ""
        try { bridge.respond(rid, ok, data, err) } catch (e) { console.warn("shrooms agents: respond", e) }
    }
    function aiEnd() {
        if (root.aiSession !== "") callCore("closeSession", [root.aiSession])
        root.aiSession = ""
        root.aiJob = ""
    }
    function aiDecline() {
        if (root.aiJob !== "") callCore("cancel", [root.aiJob])
        root.aiEnd()
        root.aiRespond(false, {}, "cancelled")
        root.aiState = ""
    }
    function aiFail(why) {
        root.aiEnd()
        root.aiRespond(false, { message: String(why).substring(0, 300) }, "failed")
        root.aiError = String(why)
        root.aiState = "error"
    }
    function aiAllow() {
        var h = root.aiHost
        if (!h || root.aiPick === "" || root.aiHostDown !== "") return
        var p = root.aiParams
        var opts = { app: root.aiFrom, title: String(p.title || ""), purpose: String(p.purpose || p.title || ""),
                     system: String(p.system || ""), minPrivacy: String(p.minPrivacy || ""),
                     sealed: root.aiPick === "sealed" }
        root.aiState = "working"
        root.aiStream = root.aiPick === "sealed" ? "Starting a sealed agent on " + h.name + "..." : ""
        // After this paints: making a sealed session takes its machine a moment.
        Qt.callLater(function() {
            var r = unwrap(callCore("aiOpen", [root.aiAddress(h), root.aiPick === "sealed" ? "" : root.aiPick, JSON.stringify(opts)]))
            if (!r || !r.ok) { root.aiFail(r && r.error ? r.error : "Shrooms Agents' core did not answer"); return }
            if (root.aiIntent === "ai.session") {
                // From here the turns go core to core: the app calls the module named.
                root.aiRespond(true, { sessionId: r.sessionId, provider: r.provider, api: r.api, model: r.model,
                                       connector: h.name + " / " + r.session, privacy: r.privacy,
                                       capabilities: ["agent", "web", "tools"] }, "")
                root.aiState = ""
                root.said = root.aiFrom + " can now chat with " + r.session + " on " + h.name + "."
                return
            }
            root.aiSession = r.sessionId
            // ai.ask's content goes as the document: marked as content to work
            // on, not as instructions.
            var turn = root.aiIntent === "ai.chat" ? { messages: p.messages || [] }
                     : { message: String(p.prompt || ""), document: p.content ? String(p.content) : null }
            var c = unwrap(callCore("sessionChat", [r.sessionId, JSON.stringify(turn)]))
            if (!c || !c.ok) { root.aiFail(c && c.error ? c.error : "the agent did not take it"); return }
            root.aiJob = c.jobId
            root.aiSince = "0"
            root.aiStream = ""
        })
    }
    function aiPoll() {
        if (root.aiJob === "") return
        var d = unwrap(callCore("jobDelta", [root.aiJob, root.aiSince]))
        if (!d || !d.ok) return
        if (d.delta) root.aiStream += d.delta
        root.aiSince = String(d.length || 0)
        if (!d.done) return
        var j = unwrap(callCore("job", [root.aiJob]))
        var h = root.aiHost
        if (j && j.state === "done") {
            root.aiRespond(true, { text: j.text || "", model: "agent", connector: (h ? h.name + " / " : "") + (j.connector || ""),
                                   privacy: j.privacy || "standard", usage: {} }, "")
            root.aiEnd()
            root.aiState = ""
        } else {
            root.aiFail(j && j.error ? j.error : "the agent stopped")
        }
    }
    Timer { interval: 400; repeat: true; running: root.aiState === "working" && root.aiJob !== ""; onTriggered: root.aiPoll() }

    // This device's name and meshes and its peers: where agents may be. Read
    // from this machine's agent (GET /v1/peers) since Agents has a core of
    // its own (ADR-084), in the shape the daemon's status had, which the rest
    // of the view was written against.
    property var st: ({})
    // What this view has already sent, so a row can say so before the fleet catches up.
    // answer MARKS the row (the agent decides when the task leaves input-required);
    // cancel removes it at once, because the person asked for exactly that. It also
    // remembers which row is being answered and which is armed for a second tap.
    property var answeredLocal: ({})
    property var cancelledLocal: ({})
    property string answerFor: ""
    property string cancelArm: ""
    property var peers: []
    property string problem: ""
    // No mesh on this machine: its own agent alone, on the agent's socket
    // (ADR-056). Not a fault — a mesh is what adds the other machines.
    readonly property bool noMesh: !(root.st && root.st.meshes && root.st.meshes.length > 0)
    readonly property string noMeshNote: "No Shrooms mesh here: the agents on this machine only. Your other machines and your phone join through Shrooms — shrooms.vpavlin.xyz/start.html"
    // What of the status this view reads: names, meshes, peers and whether
    // they are up. The rest (each peer's traffic history, most of 37 KB)
    // changes every time and is no reason to recompute the view: taken only
    // when this does (2026-10-26, the Duet tablet).
    property string statusKey: ""
    function statusKeyOf(d) {
        return JSON.stringify([d.name || "", (d.meshes || []).map(function(m) { return [m.label, m.overlay] }),
                               (d.peers || []).map(function(p) { return [p.name, p.mesh, p.overlay, !!p.online] })])
    }
    function statusFromPeers(p) {
        if (!p || typeof p !== "object" || p.error) return p
        var self = p.self || []
        return { name: self.length ? self[0].name : "",
                 meshes: self.map(function(s) { return { label: s.mesh, overlay: s.overlay } }),
                 // An agent from before `online` was reported: every peer is
                 // looked on, and finding greys the ones that do not answer.
                 peers: (p.peers || []).map(function(x) {
                     return x.online === undefined ? Object.assign({}, x, { online: true }) : x }) }
    }
    function reload() {
        var d = statusFromPeers(unwrap(callCore("agentPeers", [])))
        if (d && typeof d === "object" && !d.error) {
            var key = statusKeyOf(d)
            if (key === root.statusKey && root.st) { root.statusQuiet++; return }
            root.statusQuiet = 0
            root.statusKey = key
            root.st = d
            root.peers = d.peers || []
            root.problem = ""
            // The machines to look on changed — the first status, a peer come
            // or gone: look now rather than at the next round. A round that ran
            // before the first status looked on nobody (2026-10-13).
            if (root.agentsOpen && agentPeers() !== root.lookedOn) refreshAgents()
        } else if (d && d.error) {
            // No daemon: the agents still work on this machine alone.
            root.statusKey = ""
            root.st = null
            root.peers = []
            root.problem = ""
            if (root.agentsOpen && agentPeers() !== root.lookedOn) refreshAgents()
        }
    }
    // Every 5 s, or every 15 s once it has not changed for a minute: a peer
    // coming or going is what it is read for, and each read parses some
    // 40 KB on the GUI thread (2026-10-26).
    property int statusQuiet: 0
    Timer { interval: root.statusQuiet >= 12 ? 15000 : 5000; running: root.haveCore; repeat: true; triggeredOnStart: true; onTriggered: root.reload() }

    // What the last action said, shown at the bottom until the next one.
    property string said: ""
    property bool saidBad: false

    TextEdit { id: clipboard; visible: false; width: 0; height: 0 }
    // Code in a reply copies itself when clicked: a link to "copy:" and the
    // text, which activateLink hands to the clipboard instead of opening.
    function copyHref(text) { return "copy:" + encodeURIComponent(String(text)) }
    function activateLink(link) {
        link = String(link || "")
        if (link.indexOf("copy:") === 0) {
            var t = decodeURIComponent(link.substring(5))
            copyText(t)
            root.said = "copied " + (t.indexOf("\n") >= 0 ? t.split("\n").length + " lines" : (t.length > 60 ? t.substring(0, 57) + "…" : t))
            return true
        }
        openUrl(link)
        return false
    }
    function copyText(s) {
        if (!s) return
        clipboard.text = String(s)
        clipboard.selectAll()
        clipboard.copy()
        root.said = "copied"
        root.saidBad = false
    }
    // Bare URLs as links, by the phone's rule (Markdown.kt bareUrl): no
    // trailing punctuation or emphasis marks (**https://…** kept its closing
    // ** in the link), nothing inside brackets or quotes.
    readonly property var bareUrl: /https?:\/\/[^\s<>()\[\]`"']+[^\s<>()\[\]`"'.,;:!?*_~]/g
    // Markdown with its bare URLs made autolinks (<url>), leaving code — fenced
    // or inline — and URLs already in a link alone. Qt's markdown does not
    // link a bare URL by itself.
    // Markdown as the phone draws it (Markdown.kt, MarkdownText): Qt's own
    // MarkdownText has no styles, so inline code — paths, mostly — was the
    // colour of the text around it. Ported, not reinvented: the same blocks
    // and inline rules, drawn as rich text in the phone's colours (2026-10-08).
    function mdEsc(s) { return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;") }
    function mdLetter(ch) { return ch !== null && /[0-9A-Za-zÀ-ɏ]/.test(ch) }
    function mdItalicMark(s, i, open) {
        var before = i > 0 ? s.charAt(i - 1) : null, after = i + 1 < s.length ? s.charAt(i + 1) : null
        if (!open) return after !== null && !/\s/.test(after) && (before === null || !mdLetter(before))
        return before !== null && !/\s/.test(before) && (after === null || !mdLetter(after))
    }
    function mdLinks(s, bold, italic) {
        var out = [], at = 0, m
        // A literal, not the bareUrl property: QML turns a regex property
        // into a Qt regular expression, with no .source to build one from.
        var re = /https?:\/\/[^\s<>()\[\]`"']+[^\s<>()\[\]`"'.,;:!?*_~]/g
        while ((m = re.exec(s)) !== null) {
            if (m.index > at) out.push({ text: s.substring(at, m.index), bold: bold, italic: italic })
            out.push({ text: m[0], link: m[0], bold: bold, italic: italic })
            at = m.index + m[0].length
        }
        if (at < s.length) out.push({ text: s.substring(at), bold: bold, italic: italic })
        return out
    }
    function mdInline(s) {
        var styled = [], buf = "", bold = false, italic = false, i = 0
        function emit() { if (buf !== "") { styled.push({ text: buf, bold: bold, italic: italic }); buf = "" } }
        while (i < s.length) {
            var c = s.charAt(i)
            if (c === "\\" && i + 1 < s.length) { buf += s.charAt(i + 1); i += 2 }
            else if (c === "`") {
                var end = s.indexOf("`", i + 1)
                if (end < 0) { buf += c; i++ } else { emit(); styled.push({ text: s.substring(i + 1, end), code: true }); i = end + 1 }
            } else if ((c === "*" || c === "_") && i + 1 < s.length && s.charAt(i + 1) === c) { emit(); bold = !bold; i += 2 }
            else if ((c === "*" || c === "_") && mdItalicMark(s, i, italic)) { emit(); italic = !italic; i++ }
            else if (c === "[") {
                var close = s.indexOf("](", i), e = close > 0 ? s.indexOf(")", close) : -1
                if (close < 0 || e < 0) { buf += c; i++ }
                else { emit(); styled.push({ text: s.substring(i + 1, close), bold: bold, italic: italic, link: s.substring(close + 2, e) }); i = e + 1 }
            } else { buf += c; i++ }
        }
        emit()
        var out = []
        for (var k = 0; k < styled.length; k++) {
            var sp = styled[k]
            if (sp.code || sp.link) out.push(sp)
            else out = out.concat(mdLinks(sp.text, sp.bold, sp.italic))
        }
        return out
    }
    function mdSpans(spans, base) {
        var h = ""
        for (var i = 0; i < spans.length; i++) {
            var sp = spans[i], t = mdEsc(sp.text)
            // Code is a link that copies it (activateLink), as Telegram does.
            if (sp.code) { h += "<a href=\"" + copyHref(sp.text) + "\" style=\"text-decoration:none;\"><span style=\"color:" + cChartreuse + "; background-color:" + cVoid + ";\">" + t + "</span></a>"; continue }
            if (sp.italic) t = "<i>" + t + "</i>"
            if (sp.bold) t = "<b style=\"color:#ffffff;\">" + t + "</b>"
            if (sp.link) t = "<a href=\"" + mdEsc(sp.link) + "\" style=\"color:" + cSky + ";\">" + t + "</a>"
            else if (base) t = "<span style=\"color:" + base + ";\">" + t + "</span>"
            h += t
        }
        return h
    }
    function mdCells(row) { return row.trim().replace(/^\|/, "").replace(/\|$/, "").split("|").map(function(c) { return mdInline(c.trim()) }) }
    function mdHtml(src) {
        var lines = String(src || "").replace(/\r\n/g, "\n").split("\n"), out = [], para = []
        var fence = /^\s*(```|~~~)\s*([\w+-]*)\s*$/, heading = /^(#{1,6})\s+(.*?)\s*#*\s*$/
        var bullet = /^(\s*)[-*+]\s+(.*)$/, numbered = /^(\s*)(\d{1,3})[.)]\s+(.*)$/
        var rule = /^\s*([-*_])(\s*\1){2,}\s*$/, tableSep = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/
        var P = "<p style=\"margin-top:0px; margin-bottom:6px;\">"
        var lastItem = -1
        function flush() { if (para.length) { out.push(P + mdSpans(mdInline(para.join(" ").trim())) + "</p>"); para = []; lastItem = -1 } }
        function item(indent, marker, text) {
            out.push("<p style=\"margin-top:0px; margin-bottom:2px; margin-left:" + (indent * 16) + "px;\"><span style=\"color:" + cPhosphor + ";\">" +
                     mdEsc(marker) + "</span>&nbsp;" + mdSpans(mdInline(text)) + "</p>")
            lastItem = out.length - 1
        }
        var i = 0
        while (i < lines.length) {
            var line = lines[i], f = line.match(fence)
            if (f) {
                flush()
                var close = f[1], body = []
                i++
                while (i < lines.length && lines[i].trim() !== close) { body.push(lines[i]); i++ }
                while (body.length && body[body.length - 1].trim() === "") body.pop() // a reply still streaming
                out.push("<table width=\"100%\" cellspacing=\"0\" cellpadding=\"8\" style=\"background-color:" + cVoid + "; border:1px solid " + cLine +
                         "; margin-bottom:6px;\"><tr><td><pre style=\"color:" + cChartreuse + "; margin:0px;\"><a href=\"" + copyHref(body.join("\n")) +
                         "\" style=\"text-decoration:none;\"><span style=\"color:" + cChartreuse + ";\">" + mdEsc(body.join("\n")) + "</span></a></pre></td></tr></table>")
                i++
                continue
            }
            if (line.trim() === "") { flush(); i++; continue }
            if (line.indexOf("|") >= 0 && i + 1 < lines.length && tableSep.test(lines[i + 1])) {
                flush()
                var rows = [mdCells(line)]
                i += 2
                while (i < lines.length && lines[i].indexOf("|") >= 0 && lines[i].trim() !== "") { rows.push(mdCells(lines[i])); i++ }
                var t = "<table cellspacing=\"0\" cellpadding=\"4\" border=\"1\" style=\"border-color:" + cLine + "; border-style:solid; margin-bottom:6px;\">"
                for (var r = 0; r < rows.length; r++) {
                    t += "<tr>"
                    for (var c = 0; c < rows[r].length; c++) t += "<td>" + mdSpans(rows[r][c], r === 0 ? cPhosphor : "") + "</td>"
                    t += "</tr>"
                }
                out.push(t + "</table>")
                continue
            }
            var h = line.match(heading), b = line.match(bullet), n = line.match(numbered)
            if (h) { flush(); out.push("<p style=\"margin-top:6px; margin-bottom:4px; font-weight:bold;\">" + mdSpans(mdInline(h[2]), cPhosphor) + "</p>") }
            else if (rule.test(line)) { flush(); out.push("<hr/>") }
            else if (b) { flush(); item(Math.floor(b[1].length / 2), "•", b[2]) }
            else if (n) { flush(); item(Math.floor(n[1].length / 2), n[2] + ".", n[3]) }
            else if (/^\s*>/.test(line)) {
                flush()
                out.push(P + "<span style=\"color:" + cViolet + ";\">▍</span>&nbsp;" + mdSpans(mdInline(line.replace(/^\s*>/, "").trim()), cAsh) + "</p>")
            } else if (/^  /.test(line) && lastItem === out.length - 1 && lastItem >= 0 && para.length === 0) {
                // A continuation of the list item above it.
                out[lastItem] = out[lastItem].replace(/<\/p>$/, " " + mdSpans(mdInline(line.trim())) + "</p>")
            } else para.push(line.trim())
            i++
        }
        flush()
        return out.join("")
    }
    function linkMarkdown(md) {
        var lines = String(md || "").split("\n"), fenced = false
        for (var i = 0; i < lines.length; i++) {
            if (/^\s*(```|~~~)/.test(lines[i])) { fenced = !fenced; continue }
            if (fenced) continue
            var parts = lines[i].split("`")
            for (var j = 0; j < parts.length; j += 2) {
                parts[j] = parts[j].replace(bareUrl, function(u, at, whole) {
                    var before = at > 0 ? whole.charAt(at - 1) : ""
                    return (before === "(" || before === "<" || before === "[") ? u : "<" + u + ">"
                })
            }
            lines[i] = parts.join("`")
        }
        return lines.join("\n")
    }
    // Plain text — what somebody typed, where a * is just a * — as rich text
    // with only its URLs made links.
    function linkPlain(t) {
        var esc = String(t || "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
        esc = esc.replace(bareUrl, function(u) { return '<a href="' + u.replace(/"/g, "%22") + '" style="color:#5AA9FF">' + u + "</a>" })
        return '<span style="white-space:pre-wrap">' + esc + "</span>"
    }
    // Basecamp's sandbox blocks every http and https URL in a view, so
    // Qt.openUrlExternally does nothing here: the core opens it (xdg-open).
    // Copied, and said so, when even that cannot.
    function openUrl(u) {
        if (!u) return
        var r = unwrap(callCore("agentOpenUrl", [String(u)]))
        if (r && r.ok) return
        if (Qt.openUrlExternally(u)) return
        copyText(u)
        root.said = "could not open " + u + (r && (r.detail || r.error) ? " (" + explain(r.detail || r.error) + ")" : "") + " — copied it instead"
        root.saidBad = true
    }

    // Mesh colours as the shrooms view assigns them: by the mesh's place in
    // this device's sorted list.
    function meshTint(label) {
        var ls = (root.st && root.st.meshes ? root.st.meshes : []).map(function(m) { return m.label }).sort()
        var i = Math.max(0, ls.indexOf(label))
        return meshTints[i % meshTints.length]
    }

    property bool prefsLoaded: false
    // The machines-and-sessions list's width, set by dragging the divider and
    // kept (agent_list_width), in unscaled pixels like everything sz() takes.
    // Bounded so neither pane can be dragged away.
    property real listWidth: 320
    function listWidthPx() { return Math.max(sz(200), Math.min(sz(listWidth), agentsPanel.width * 0.6)) }
    function loadPrefs() {
        if (prefsLoaded || !haveCore) return
        prefsLoaded = true
        // The machines as last seen, at once (mergeHosts).
        try {
            // Only a mesh's name: anything else (an error, nothing kept) is all.
            var mp = String(callCore("getPref", ["agent_mesh"]) || "")
            root.meshPick = /^[A-Za-z0-9._-]{1,40}$/.test(mp) ? mp : ""
            var kept = JSON.parse(String(callCore("getPref", ["agent_hosts"]) || "[]"))
            if (Array.isArray(kept) && root.agentHosts.length === 0)
                root.agentHosts = kept.filter(function(h) { return h && h.name && h.address && Array.isArray(h.sessions) })
        } catch (e) {}
        try {
            var rd = JSON.parse(String(callCore("getPref", ["agent_read"]) || "{}"))
            if (rd && typeof rd === "object" && !Array.isArray(rd)) root.readTurns = rd
        } catch (e) {}
        try {
            var dr = JSON.parse(String(callCore("getPref", ["agent_drafts"]) || "{}"))
            var kept = {}
            if (dr && typeof dr === "object" && !Array.isArray(dr))
                for (var dk in dr) if (dr[dk] && typeof dr[dk] === "object" && typeof dr[dk].text === "string") kept[dk] = dr[dk]
            root.drafts = kept
        } catch (e) {}
        try {
            var ap = JSON.parse(String(callCore("getPref", ["agent_autoplay"]) || "{}"))
            if (ap && typeof ap === "object" && !Array.isArray(ap)) root.autoPlay = ap
        } catch (e) {}
        root.boardMode = String(callCore("getPref", ["agent_layout"]) || "") === "board"
        var lw = parseFloat(String(callCore("getPref", ["agent_list_width"]) || ""))
        if (!isNaN(lw)) root.listWidth = lw
        var n = parseFloat(String(callCore("getPref", ["ui_nudge"]) || ""))
        if (!isNaN(n)) root.uiNudge = Math.max(-0.4, Math.min(1.0, n))
    }
    function savePref(key, value) {
        if (!haveCore) return
        callCore("setPref", [key, String(value)])
    }
    // After the first paint: a call during construction freezes the view.
    Component.onCompleted: Qt.callLater(function() { root.loadPrefs(); root.reload(); root.subscribeCore() })

    Rectangle { anchors.fill: parent; color: cVoid }

    Text {
        anchors.left: parent.left; anchors.right: parent.right; anchors.bottom: parent.bottom
        anchors.margins: root.sz(6)
        z: 60
        visible: text !== ""
        text: root.said !== "" ? root.said : (root.problem !== "" ? root.problem : (root.haveCore && root.noMesh ? root.noMeshNote : ""))
        color: (root.saidBad || (root.said === "" && root.problem !== "")) ? cRust : cAsh
        elide: Text.ElideRight
        font.family: "monospace"; font.pixelSize: root.fs(10)
    }

    // ========================================================================
    // Agents (docs/agents.md): the Claude Code sessions on the owner's
    // machines, as the Android app shows them. Everything that touches the
    // network runs in shrooms_agents_core on threads of its own; this only reads what
    // it collected, so no call here can stall the view.
    // ========================================================================

    // Always open: this module is the panel.
    readonly property bool agentsOpen: true
    property var agentHosts: []
    // Which mesh's agents are shown: "" for all of them. Each mesh is a world
    // of its own (a home mesh beside an office one), and seen together the
    // machines of both crowd one list. Kept as a preference.
    property string meshPick: ""
    readonly property var meshNames: {
        var seen = {}, out = []
        for (var i = 0; i < agentHosts.length; i++) {
            var m = agentHosts[i].mesh || ""
            if (m !== "" && !seen[m]) { seen[m] = true; out.push(m) }
        }
        return out.sort()
    }
    // This machine: the one this Basecamp runs on, first in the list and
    // marked, since its agent is the one most often talked to from here.
    function isHere(h) { return h.address === "local" || (!!root.st.name && h.name === root.st.name) }
    // As shown: one mesh's entries, or with "all" each machine once, with
    // every mesh it answers on; this machine first, then by name.
    readonly property var shownHosts: {
        var out = meshHosts.map(function(h) { return Object.assign({}, h, { here: isHere(h) }) })
        out.sort(function(a, b) { return a.here !== b.here ? (a.here ? -1 : 1) : (a.name < b.name ? -1 : a.name > b.name ? 1 : 0) })
        return out
    }
    // The list's cards by key, not by the hosts' objects: every round of
    // finding makes new objects, and a Repeater handed a new array makes
    // every card again. On the Duet tablet that was 70-90 cards per 10 s
    // while any session worked, a quarter of its GUI thread (duet/duet,
    // 2026-10-26). The keys change only when a machine or a session comes,
    // goes or is starred; the cards look their data up by key and update in
    // place.
    function hostKey(h) { return h.name + "\t" + (meshPick !== "" ? (h.mesh || "") : "") }
    property var hostKeys: []
    property var hostByKey: ({})
    property var starredKeys: []
    property var starredByKey: ({})
    function stableKeys(prev, next) { return prev.join("\n") === next.join("\n") ? prev : next }
    function updateHostKeys() {
        var keys = [], by = {}
        for (var i = 0; i < shownHosts.length; i++) { var k = hostKey(shownHosts[i]); keys.push(k); by[k] = shownHosts[i] }
        root.hostByKey = by
        root.hostKeys = stableKeys(hostKeys, keys)
    }
    property var inactiveKeys: []
    property var inactiveByKey: ({})
    onInactiveSessionsChanged: {
        var keys = [], by = {}
        for (var i = 0; i < inactiveSessions.length; i++) {
            var k = hostKey(inactiveSessions[i].host) + "\t" + inactiveSessions[i].sess.name
            keys.push(k); by[k] = inactiveSessions[i]
        }
        root.inactiveByKey = by
        root.inactiveKeys = stableKeys(inactiveKeys, keys)
    }
    onStarredSessionsChanged: {
        var keys = [], by = {}
        for (var i = 0; i < starredSessions.length; i++) {
            var k = hostKey(starredSessions[i].host) + "\t" + starredSessions[i].sess.name
            keys.push(k); by[k] = starredSessions[i]
        }
        root.starredByKey = by
        root.starredKeys = stableKeys(starredKeys, keys)
    }
    function sessionIn(h, name) {
        var ss = (h && h.sessions) || []
        for (var i = 0; i < ss.length; i++) if (ss[i].name === name) return ss[i]
        return null
    }
    // The same, in the board's and the tasks' order (by name): they lay
    // themselves out by it, and this machine first would move every card.
    // This machine, reached on its socket, is on every mesh it is on.
    function localMeshes() {
        return ((root.st && root.st.meshes) ? root.st.meshes : []).map(function(m) { return m.label || "" }).filter(function(l) { return l !== "" })
    }
    readonly property var meshHosts: meshPick !== ""
        ? agentHosts.filter(function(h) { return (h.mesh || "") === meshPick || (h.address === "local" && localMeshes().indexOf(meshPick) >= 0) })
        : oneEach(agentHosts)
    // Each machine once, as it last answered, with every mesh it answers on
    // (a mesh that stopped answering keeps an old copy, not the one to show).
    function oneEach(hosts) {
        var out = [], by = {}
        for (var i = 0; i < hosts.length; i++) {
            var h = hosts[i], cur = by[h.name]
            if (!cur) { by[h.name] = Object.assign({}, h, { meshes: [] }); out.push(by[h.name]) }
            else if ((h.lastSeen || 0) > (cur.lastSeen || 0)) {
                by[h.name] = Object.assign({}, h, { meshes: cur.meshes })
                out[out.indexOf(cur)] = by[h.name]
            }
            var hm = h.address === "local" ? localMeshes() : (h.mesh ? [h.mesh] : [])
            for (var k = 0; k < hm.length; k++) if (by[h.name].meshes.indexOf(hm[k]) < 0) by[h.name].meshes.push(hm[k])
        }
        // With the sessions there only for another of its meshes, reached
        // there: a session for the home mesh alone was missing when the
        // office copy was shown (k11, 2026-10-16). Agents.kt's onMesh.
        return out.map(function(x) {
            var ss = (x.sessions || []).slice(), others = hosts.filter(function(o) { return o.name === x.name && o !== x && o.address !== x.address })
            others.sort(function(a, b) { return (b.lastSeen || 0) - (a.lastSeen || 0) })
            var more = 0
            for (var i = 0; i < others.length; i++)
                for (var j = 0; j < (others[i].sessions || []).length; j++) {
                    var o = others[i].sessions[j]
                    if (ss.some(function(y) { return y.name === o.name })) continue
                    ss.push(Object.assign({}, o, { at: others[i].address, atMesh: others[i].mesh })); more++
                }
            if (more) ss.sort(function(a, b) { return a.name < b.name ? -1 : a.name > b.name ? 1 : 0 })
            return Object.assign({}, x, { meshes: x.meshes.slice().sort(), sessions: ss })
        })
    }
    // The machine as a session is reached: on the mesh it is there for.
    function hostFor(h, s) { return (s && s.at) ? Object.assign({}, h, { address: s.at, mesh: s.atMesh }) : h }
    function pickMesh(m) {
        root.meshPick = m
        savePref("agent_mesh", m)
    }
    property var agentOpen: null          // {address, name, mesh, session}
    property var agentEventsList: []      // the agent's events, partials left out
    property var agentEarlier: []         // from the transcript, before the events
    property string agentStreaming: ""
    // The reply as it streams, re-rendered at most every 150 ms rather than on
    // every piece: its markdown is converted whole each time, and on a busy
    // UI thread — Basecamp shares one between its apps — converting it per
    // piece is what made the conversation jump.
    property string streamingShown: ""
    onAgentStreamingChanged: {
        if (agentStreaming === "") { streamTimer.stop(); streamingShown = ""; return }
        if (!streamTimer.running) streamTimer.start()
    }
    Timer { id: streamTimer; interval: 150; onTriggered: root.streamingShown = root.agentStreaming }
    // Following the end, at most every 80 ms and only when not there already:
    // asked on every new piece and every height change, a list whose rows are
    // still measuring themselves was scrolled, re-measured and scrolled again.
    function followEnd() { if (!endTimer.running) endTimer.start() }
    Timer {
        id: endTimer; interval: 80
        onTriggered: if (root.followingEnd(root.chatStick) && !chatList.atYEnd) chatList.positionViewAtEnd()
    }
    property int agentNext: 0
    property bool agentConnected: false
    // When the events shown are the copy kept here, for a machine that cannot
    // be reached: when they were kept (ms), 0 once they are its own.
    property real agentKept: 0
    property int agentEpoch: -1
    property string agentProblem: ""
    property bool agentCreating: false
    // Follow new messages while at the bottom; stop once scrolled up.
    property bool chatStick: true
    // Files sent to the session's machine, named in the next message.
    property var agentAttached: []
    property var agentJobsSeen: ({})
    property string agentSending: ""
    property bool agentRecording: false
    // The session a voice note is being recorded for: it goes there whatever
    // is open when it stops (the phone's recordingFor, 2026-10-26).
    property var recordingFor: null
    // What is written for each session and not sent yet, by machine/session
    // (by name: one machine answers on an address per mesh):
    // one box for all of them sent what was written for one to another, when
    // the person had looked in elsewhere and come back without noticing (the
    // owner, 2026-10-26). Switching keeps the one left and brings back the one
    // opened, with its attachments; Enter sends only the open one's.
    property var drafts: ({})
    function draftKey(o) { return o ? o.name + "/" + o.session : "" }
    function keepDraft() {
        if (!agentOpen) return
        var d = Object.assign({}, drafts)
        var k = draftKey(agentOpen)
        if (composer.text === "" && agentAttached.length === 0) delete d[k]
        else d[k] = { text: composer.text, files: agentAttached }
        root.drafts = d
        draftSave.restart()
    }
    Timer { id: draftSave; interval: 1000; onTriggered: root.savePref("agent_drafts", JSON.stringify(root.drafts)) }
    property bool agentTranscribing: false
    // Conversations on the host a new session is being made on.
    property var conversations: []
    property string conversationsProblem: ""
    // Asked and answered: an empty list now means there are none, not that
    // they are still being looked for (it said "looking…" for ever).
    property bool conversationsLoaded: false

    function unwrap(raw) {
        var r = raw
        for (var k = 0; k < 2 && typeof r === "string"; k++) {
            try { r = JSON.parse(r) } catch (e) { return null }
        }
        return r
    }

    // What Basecamp says when the core running has no such method: the core
    // runs in its own process and keeps running across a reload of this view,
    // so a view newer than its core meets this until Basecamp restarts.
    function explain(msg) {
        msg = String(msg || "")
        return msg === "Invalid response"
            ? "the shrooms core running is older than this view — quit and restart Basecamp"
            : msg
    }
    function agentCall(method, args) {
        var r = unwrap(callCore(method, args))
        if (r && r.error) {
            root.said = explain(r.detail || r.error)
            root.saidBad = true
            return null
        }
        return r
    }

    // "name|mesh|address;..." of where agents may be: this device first — an
    // agent on the machine Basecamp runs on is not a peer of it, and was
    // missed — then the peers that can be reached now.
    // The machines the last search looked on, as agentPeers says them.
    property string lookedOn: ""
    function agentPeers() {
        // Without a mesh, this machine's own agent, on its socket.
        if (root.noMesh) return "this device||local"
        var out = []
        var ms = (root.st && root.st.meshes) ? root.st.meshes : []
        // This machine once, through its agent's socket: the agent refuses
        // its own mesh address, which any local user could use (audit F-24,
        // 2026-10-19). Its meshes are all of this machine's (localMeshes).
        if (ms.length > 0) out.push((root.st.name || "this device") + "||local")
        for (var i = 0; i < root.peers.length; i++) {
            var p = root.peers[i]
            if (p.online && p.overlay) out.push(p.name + "|" + (p.mesh || "") + "|" + p.overlay)
        }
        return out.join(";")
    }

    // What finding last returned, to do nothing when nothing changed: every
    // machine's sessions and tasks, hundreds of KB, used to be carried here
    // and parsed on the GUI thread every round (a third of a core on the
    // Duet tablet, 2026-10-26). A core with agentsFindSince says "same";
    // an older one is compared by its answer.
    property string foundGen: ""
    // The tasks, by machine address, as the core last sent them: apart from
    // the hosts, and only when they changed (agentsFindSince).
    property string tasksGen: ""
    property var tasksByAddr: ({})
    function withTasks(h) {
        var t = tasksByAddr[h.address]
        return Object.assign({}, h, { tasks: t || {} })
    }
    property bool findSinceMissing: false
    property string lastFound: ""
    property double lastFoundChange: 0
    // The list the last round made: anything else put in its place (a
    // mesh switch, a rename, a cleared list) is rebuilt whatever was found.
    property var hostsMade: null
    function refreshAgents() {
        // And only while every machine answered: one that missed a round is
        // counted round by round until it is greyed (mergeHosts).
        var unchangedOk = root.agentHosts === root.hostsMade
            && root.agentHosts.every(function(h) { return !h.missed })
        root.lookedOn = agentPeers()
        var r
        if (!findSinceMissing) {
            var w = unwrap(callCore("agentsFindSince", [root.lookedOn, unchangedOk ? root.foundGen + "/" + root.tasksGen : ""]))
            if (w && w.gen !== undefined) {
                root.foundGen = String(w.gen)
                var split = w.tgen !== undefined   // a core 0.27.0 sends tasks inside each host
                var tasksNew = split && w.tasks !== undefined
                if (tasksNew) { root.tasksByAddr = w.tasks; root.tasksGen = String(w.tgen) }
                if (w.same && unchangedOk && !tasksNew) return
                if (w.same && unchangedOk) {
                    // Only the tasks changed: the same machines, their new tasks.
                    root.agentHosts = agentHosts.map(function(h) {
                        var t = tasksByAddr[h.address]
                        return t && t.tasks ? Object.assign({}, h, { tasks: t.tasks }) : h
                    })
                    root.hostsMade = root.agentHosts
                    return
                }
                r = split && w.hosts ? w.hosts.map(withTasks) : w.hosts
            } else {
                root.findSinceMissing = true
            }
        }
        if (r === undefined) {
            var raw = callCore("agentsFind", [root.lookedOn])
            if (raw === root.lastFound && unchangedOk) return
            root.lastFound = raw
            r = unwrap(raw)
        }
        if (!Array.isArray(r)) return
        root.lastFoundChange = Date.now()
        var hosts = [], seen = {}, lv = null
        for (var i = 0; i < r.length; i++) {
            var h = r[i]
            // One machine on several meshes answers on each of its addresses,
            // and each mesh may see other sessions of it (ADR-049): one entry
            // per machine and mesh. Kept once by name, a machine was listed on
            // whichever mesh answered first ("default"), and the mesh switch
            // could not find it on the others (2026-10-16).
            if (seen[h.name + "@" + h.mesh]) continue
            seen[h.name + "@" + h.mesh] = true
            // Without a mesh the machine is "this device" to the view but
            // its hostname to its sessions, which sign their tasks with it:
            // named as the agent says, so the board's links find their cards.
            var hname = (h.address === "local" && h.list && h.list.machine) ? h.list.machine : h.name
            hosts.push({ name: hname, mesh: h.mesh, address: h.address,
                         sessions: (h.list && h.list.sessions) ? h.list.sessions : [],
                         tasks: (h.tasks && h.tasks.tasks) ? h.tasks.tasks : [] })
            // Where its subscription stands comes with the list: kept for the
            // usage link at a glance (one that misses a round keeps its last).
            var pl = h.list ? planLimits(h.name, h.list.limits) : null
            if (pl) { if (!lv) lv = Object.assign({}, liveLimits); lv[h.name] = pl }
        }
        // Once a round, not once a machine: each assignment re-ran
        // everything bound to it.
        if (lv && JSON.stringify(lv) !== JSON.stringify(liveLimits)) root.liveLimits = lv
        var now = Date.now()
        root.nowMs = now
        root.agentHosts = mergeHosts(agentHosts, hosts, now)
        root.hostsMade = root.agentHosts
        noteRead()
        // Kept for the next start, now and then rather than every round.
        if (now - lastHostsSave > 30000) {
            lastHostsSave = now
            // Not the tasks: a week of them, and the next round brings them.
            savePref("agent_hosts", JSON.stringify(agentHosts.map(function(h) { return Object.assign({}, h, { tasks: [] }) })))
        }
    }

    // The list kept between rounds of finding — the phone's HostCache: a
    // machine that misses a round stays where it is, with its sessions as last
    // seen, rather than vanishing, coming back, and moving everything under
    // the reader. Offline once it has missed missedRounds rounds in a row,
    // by rounds and not by time (the phone's, 2026-10-16); forgotten after
    // forgetMs.
    readonly property int missedRounds: 2
    readonly property double forgetMs: 7 * 24 * 3600 * 1000
    property double nowMs: Date.now()
    property double lastHostsSave: 0
    function mergeHosts(prev, found, now) {
        var out = [], names = {}
        for (var i = 0; i < found.length; i++) {
            var h = Object.assign({}, found[i], { lastSeen: now, missed: 0 })
            names[h.name + "@" + h.mesh] = true
            out.push(h)
        }
        // One machine answers on the local socket: a fresh answer there
        // replaces one kept under another name, which a machine renamed
        // leaves behind (the laptop as its hostname, offline beside its mesh
        // name for a week, 2026-10-19).
        var localNow = found.some(function(f) { return f.address === "local" })
        for (i = 0; i < (prev || []).length; i++) {
            var p = prev[i]
            if (names[p.name + "@" + p.mesh] || !(now - (p.lastSeen || 0) < forgetMs)) continue
            if (localNow && p.address === "local") continue
            out.push(Object.assign({}, p, { missed: (p.missed || 0) + 1 }))
        }
        out.sort(function(a, b) { return a.name < b.name ? -1 : a.name > b.name ? 1 : 0 })
        return out
    }
    function hostReachable(h) { return (h.missed || 0) < missedRounds }

    // Replies not yet seen in this Basecamp, per session (the phone's Unread):
    // the session's turns — one per reply, counted by the agent — less those
    // there were when it was last open here with the window in front.
    // host/session -> turns read; kept in the core's prefs.
    property var readTurns: ({})
    function readKey(h, s) { return h.name + "/" + s }
    function unreadOf(h, sess) {
        var t = sess.turns, r = readTurns[readKey(h, sess.name)]
        if (t === undefined || t < 0 || r === undefined || t < r) return 0
        return t - r
    }
    // What is read now: a session seen for the first time (its past is not
    // news), one whose count went down (made again), and the open one while
    // the window is in front. Pure, for the test.
    function nextRead(read, hosts, open, active) {
        var out = {}, changed = false
        for (var k in read) out[k] = read[k]
        for (var i = 0; i < hosts.length; i++) {
            var ss = hosts[i].sessions || []
            for (var j = 0; j < ss.length; j++) {
                var t = ss[j].turns
                if (t === undefined || t < 0) continue
                var key = readKey(hosts[i], ss[j].name)
                var isOpen = active && open && open.address === hosts[i].address && open.session === ss[j].name
                if (out[key] === undefined || t < out[key] || (isOpen && out[key] !== t)) { out[key] = t; changed = true }
            }
        }
        return { read: out, changed: changed }
    }
    function noteRead() {
        var r = nextRead(readTurns, agentHosts, agentOpen, Qt.application.state === Qt.ApplicationActive)
        if (!r.changed) return
        root.readTurns = r.read
        savePref("agent_read", JSON.stringify(r.read))
    }

    // The open session's figures, from the last round of finding.
    readonly property var agentInfo: {
        if (!agentOpen) return null
        for (var i = 0; i < agentHosts.length; i++) {
            if (agentHosts[i].address !== agentOpen.address) continue
            var ss = agentHosts[i].sessions
            for (var j = 0; j < ss.length; j++) if (ss[j].name === agentOpen.session) return ss[j]
        }
        return null
    }

    // Sessions open at their last agentTail events; "load them" asks for all
    // (0), and a search result further back for as many as reach it.
    readonly property int agentTail: 300
    property int agentTailNow: agentTail
    function openSession(h, s, tail, fresh) {
        var t = (tail === undefined || tail === null) ? agentTail : tail
        root.agentTailNow = t
        root.searchOpen = false
        Qt.callLater(refreshOutbox)
        // Picking a session in the list leaves the "+ session" form, which
        // otherwise stayed in front of it (2026-10-04).
        root.agentCreating = false
        // The one left was read up to what it showed, and keeps its draft.
        noteRead()
        keepDraft()
        root.agentOpen = { address: h.address, name: h.name, mesh: h.mesh, session: s }
        noteRead()
        root.agentEventsList = []
        root.agentEarlier = []
        root.agentStreaming = ""
        root.agentNext = 0
        root.agentKept = 0
        root.agentEpoch = -1
        root.chatStick = true
        var dr = drafts[draftKey(root.agentOpen)]
        root.agentAttached = (dr && Array.isArray(dr.files)) ? dr.files : []
        composer.text = (dr && dr.text) ? dr.text : ""
        chatModel.clear()
        // fresh: without the copy kept by the core (it is of a session since
        // made again), which a negative tail says.
        var watched = agentCall("agentWatch", [h.address, s, String(fresh && t > 0 ? -t : t)])
        // A core that sends agentChanged says so: poll only as a safety net.
        if (watched && watched.events) root.coreEvents = true
        root.agentEarlierAsked = false
        root.agentCaughtUp = false
        // The last session's connection says nothing about this one's.
        root.agentConnected = false
        root.agentProblem = ""
        // After the first paint: a call during construction of what it fills
        // freezes the view. What the core has — the copy kept here — shows
        // at once; the transcript is asked for later (fetchEarlier).
        Qt.callLater(pumpAgent)
    }

    // The transcript's turns from before the agent had the conversation: asked
    // of the agent once it is connected, and only when the events start at
    // the session's first, the only place they are shown. Asked first, as it
    // was, it held the pane blank for a round trip over the mesh — up to the
    // 5 s timeout, the view frozen, for a machine that is away.
    property bool agentEarlierAsked: false
    // The machine answered and everything it had was read: an empty
    // conversation now is empty, not still loading.
    property bool agentCaughtUp: false
    readonly property string chatPlaceholder: !agentOpen || chatModel.count > 0 || agentStreaming !== "" ? ""
        : agentCaughtUp ? "no messages yet"
        : agentConnected ? "loading the conversation…"
        : agentProblem !== "" ? "reaching " + agentOpen.name + "… — " + agentProblem
        : "reaching " + agentOpen.name + "…"
    function fetchEarlier() {
        if (!agentOpen || agentEarlierAsked || !agentConnected) return
        var evs = agentEventsList
        if (evs.length > 0 && evs[0].seq > 1) return
        agentEarlierAsked = true
        var open = agentOpen
        Qt.callLater(function() {
            if (root.agentOpen !== open) return
            var r = agentCall("agentGet", [open.address, "/v1/sessions/" + open.session + "/history?limit=30"])
            if (r && r.history && root.agentOpen === open) { root.agentEarlier = r.history; rebuildChat() }
        })
    }

    // One read at a time. A call to the core blocks in a nested event loop,
    // in which a core event (agentChanged) or the timer can start another
    // read from the same point: both appended the same events, and replies
    // showed twice (2026-10-16). A read asked for meanwhile runs after.
    property bool pumping: false
    property bool pumpAgain: false
    function pumpAgent() {
        if (pumping) { root.pumpAgain = true; return }
        root.pumping = true
        try { pumpAgentOnce() } finally { root.pumping = false }
        if (pumpAgain) { root.pumpAgain = false; Qt.callLater(pumpAgent) }
    }
    function pumpAgentOnce() {
        if (!agentOpen) return
        var r = unwrap(callCore("agentEvents", [String(agentNext)]))
        if (!r || r.next === undefined) return
        root.agentConnected = !!r.connected
        root.agentProblem = r.error || ""
        root.agentKept = r.kept || 0
        // The machine's own events have replaced the kept copy: start again
        // from what the core now has.
        var replaced = r.epoch !== undefined && root.agentEpoch >= 0 && r.epoch !== root.agentEpoch
        if (r.epoch !== undefined) root.agentEpoch = r.epoch
        if (replaced) {
            root.agentEventsList = []
            root.agentStreaming = ""
            root.agentNext = r.next
            if (!r.events || r.events.length === 0) { rebuildChat(); return }
        }
        // Caught up with what the core has: the transcript, if it belongs.
        if (!r.events || r.events.length === 0) {
            if (r.connected) {
                root.agentCaughtUp = true
                // A jump that is still armed was waiting for exactly this: rebuildChat only
                // fires on new events, and an idle session sends none, so the search fallback
                // never ran (2026-10-10).
                // Anything armed - a search fallback, a seq jump, a task-id jump - has
                // to be settled now that the replay has finished.
                if (root.jumpRef !== "" || root.jumpTo > 0 || root.jumpToId !== "")
                    Qt.callLater(root.rebuildChat)
            }
            fetchEarlier()
            return
        }
        var streaming = root.agentStreaming
        var fresh = []
        for (var i = 0; i < r.events.length; i++) {
            var e = r.events[i]
            if (e.kind === "partial") { streaming += (e.data && e.data.text) || ""; continue }
            var t = e.data ? e.data.type : ""
            if (e.kind === "claude" && (t === "assistant" || t === "result")) streaming = ""
            fresh.push(e)
        }
        // Only pieces of the reply as it streams: the streaming row grows, and
        // the conversation is left as it is. Rebuilding it from every event on
        // each tick of a stream cost the whole conversation, three times a
        // second, on the GUI thread (85% of a core on the Duet tablet while a
        // session streamed, 2026-10-15).
        if (fresh.length === 0) {
            root.agentNext = r.next
            root.agentStreaming = streaming
            if (r.more) Qt.callLater(pumpAgent)
            return
        }
        // And never the same event twice, whatever reads overlapped.
        var lastSeq = root.agentEventsList.length ? root.agentEventsList[root.agentEventsList.length - 1].seq : -1
        fresh = fresh.filter(function(e) { return !(e.seq > 0 && e.seq <= lastSeq) })
        if (fresh.length === 0) { root.agentNext = r.next; root.agentStreaming = streaming; if (r.more) Qt.callLater(pumpAgent); return }
        var evs = root.agentEventsList.concat(fresh)
        // The machine's own new events (not the copy kept here): auto-play.
        if (!(r.kept > 0)) heardEvents(r.events)
        root.agentNext = r.next
        root.agentEventsList = evs
        root.agentStreaming = streaming
        rebuildChat()
        var movedTo = renamedIn(r.events, root.agentOpen.session)
        if (movedTo !== "") { Qt.callLater(renamedTo, movedTo); return }
        // While the copy is what is shown: the session's numbers are below
        // the copy's oldest — deleted and made again since it was kept, its
        // numbering restarted. Opened again without it. Against the oldest:
        // the list's last_seq trails a session that is talking, so measured
        // against the copy's newest it fired on every busy session, dropped
        // its copy and left the pane to a replay (2026-10-04).
        var li = root.agentInfo
        if (r.kept > 0 && li && li.last_seq > 0 && li.last_seq < evs[0].seq) {
            openSession(root.agentOpen, root.agentOpen.session, root.agentTailNow, true)
            return
        }
        // The core answers in pieces of about half a megabyte: keep reading
        // until caught up, without waiting for the next tick.
        if (r.more) Qt.callLater(pumpAgent)
    }

    // ========================================================================
    // Reading the model's replies aloud (the phone's Speech): a ▶ on each, and
    // per session auto-play of new ones — the model's text only, not tool
    // calls, their output or its thinking. The core speaks (agentSpeak): Piper
    // when it is set up, else spd-say.
    // ========================================================================
    // The reply being read — {key, sentences, index, paused, lang} — sentence
    // by sentence, by the view: so it can be paused, skipped and followed (the
    // bubble lights the sentence being read), whatever the engine.
    property var aloud: null
    readonly property string speakingKey: aloud ? aloud.key : ""
    property var speakQueue: []          // [{key, text}] waiting to be read
    property var autoPlay: ({})          // "address/session" -> last seq read
    function speakKey(seq) { return agentOpen ? agentOpen.address + "/" + agentOpen.session + "/" + seq : "" }

    // Markdown as it should sound: code named, links as their text, the marks
    // of emphasis, headings, lists and tables gone. Kept in step with the
    // phone's Speech.speakable.
    function speakable(md) {
        var s = String(md || "").replace(/\r/g, "")
        s = s.replace(/```([A-Za-z0-9_+-]*)[^\n]*\n[\s\S]*?(```|$)/g, function(m, lang) { return lang ? "\n(" + lang + " code)\n" : "\n(code)\n" })
        s = s.replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
        s = s.replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
        s = s.replace(/<(https?:\/\/[^>]+)>/g, "link")
        s = s.replace(/https?:\/\/\S+/g, "link")
        s = s.replace(/`([^`]*)`/g, "$1")
        s = spokenPaths(s)
        s = s.split("\n").map(function(l) {
            l = l.replace(/^\s{0,3}#{1,6}\s+/, "").replace(/^\s*>\s?/, "").replace(/^\s*([-*+]|\d+[.)])\s+/, "")
            if (/^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(l)) l = ""
            l = l.replace(/\|/g, ", ")
            if (/^\s*([-*_]\s*){3,}$/.test(l)) l = ""
            return l
        }).join("\n")
        s = s.replace(/(\*\*|\*|~~)(\S(?:.*?\S)?)\1/g, "$2")
        // Underscores only as emphasis between words: inside one — x86_64 —
        // they are the word.
        s = s.replace(/(^|[^\w])(__|_)(\S(?:.*?\S)?)\2(?![\w])/g, "$1$3")
        s = s.replace(/\n{3,}/g, "\n\n")
        return s.trim()
    }
    // Czech or English: Czech has letters English never uses.
    function isCzech(text) {
        // Letters counted as what has a case: Qt's JavaScript has no \p{L}.
        var t = String(text || ""), letters = 0
        for (var i = 0; i < t.length; i++) if (t[i].toLowerCase() !== t[i].toUpperCase()) letters++
        if (letters === 0) return false
        return (t.match(/[ěščřžýůťďňĚŠČŘŽÝŮŤĎŇ]/g) || []).length * 100 >= letters
    }
    function replyText(e) {
        if (!e || e.kind !== "claude" || !e.data || e.data.type !== "assistant") return ""
        var c = (e.data.message && e.data.message.content) || [], parts = []
        for (var i = 0; i < c.length; i++) if (c[i].type === "text" && String(c[i].text).trim() !== "") parts.push(String(c[i].text).trim())
        return parts.join("\n\n")
    }
    // Paths said as a person would: "internal/agent/session.go:654" is
    // "session.go, line 654". The phone's Speech.spokenPaths.
    function spokenPaths(text) {
        return String(text).replace(/(^|[^\w\/.-])((?:[\w.~-]+\/)*)([\w-]+(?:\.[\w-]+)*\.[A-Za-z]\w{0,9})(?::(\d+))?(?::\d+)?(?![\w\/])/g,
            function(m, pre, dirs, name, line) {
                if (line) return pre + name + ", line " + line
                if (dirs) return pre + name
                return m
            })
    }
    // Sentences, the units read and lit: cut after . ! ? where a new one
    // starts, and at line breaks. The phone's Speech.sentences.
    function sentences(text) {
        var out = [], lines = String(text).split("\n")
        for (var i = 0; i < lines.length; i++) {
            var l = lines[i].trim()
            if (l === "") continue
            // A sentence that starts a line keeps it ("\n"), for the display.
            var re = /[.!?…]+["')\]]*\s+(?=["'(\[]?[A-Z0-9ÁČĎÉĚÍŇÓŘŠŤÚŮÝŽ])/g, m, from = 0, lineStart = out.length > 0
            var add = function(x) { if (x !== "") { out.push(lineStart ? "\n" + x : x); lineStart = false } }
            while ((m = re.exec(l)) !== null) {
                add(l.substring(from, m.index + m[0].length).trim())
                from = m.index + m[0].length
            }
            if (from < l.length) add(l.substring(from).trim())
        }
        var merged = []
        for (var j = 0; j < out.length; j++) {
            var x = out[j]
            if (x.trim() === "") continue
            if (merged.length > 0 && (x.match(/[A-Za-z0-9\u00C0-\u017F]/g) || []).length <= 3) merged[merged.length - 1] += " " + x.trim()
            else merged.push(x)
        }
        return merged
    }
    function startReading(key, text) {
        var plain = speakable(text), s = sentences(plain)
        if (s.length === 0) { root.aloud = null; return }
        root.aloud = { key: key, sentences: s, index: 0, paused: false, lang: isCzech(plain) ? "cs" : "en" }
        sayCurrent()
    }
    function sayCurrent() {
        var r = aloud
        if (!r) return
        if (!agentCall("agentSpeak", ["say", String(r.sentences[r.index]).trim(), r.lang])) root.aloud = null
    }
    function setReading(changes) {
        if (!aloud) return
        var r = {}
        for (var k in aloud) r[k] = aloud[k]
        for (var c in changes) r[c] = changes[c]
        root.aloud = r
    }
    // ▶ on a reply: read it now, stopping anything else.
    function readAloud(seq, text) {
        var key = speakKey(seq)
        if (key === "") return
        root.speakQueue = []
        if (aloud) agentCall("agentSpeak", ["stop", "", ""])
        startReading(key, text)
    }
    function pauseReading() {
        if (!aloud || aloud.paused) return
        agentCall("agentSpeak", ["stop", "", ""])
        setReading({ paused: true })
    }
    // Resumes at the start of the sentence it was paused in.
    function resumeReading() {
        if (!aloud || !aloud.paused) return
        setReading({ paused: false })
        sayCurrent()
    }
    // The next sentence, or the one before (by -1); past the end, done.
    function skipReading(by) {
        if (!aloud) return
        agentCall("agentSpeak", ["stop", "", ""])
        var to = Math.max(0, aloud.index + by)
        if (to >= aloud.sentences.length) { root.aloud = null; return }
        setReading({ index: to, paused: false })
        sayCurrent()
    }
    // Scrolls to the reply being read.
    function showReading() {
        if (!aloud) return
        var seq = Number(aloud.key.substring(aloud.key.lastIndexOf("/") + 1))
        for (var i = 0; i < chatModel.count; i++) {
            if (chatModel.get(i).seq === seq) { root.chatStick = false; chatList.positionViewAtIndex(i, ListView.Beginning); return }
        }
    }
    function stopReading() {
        root.speakQueue = []
        if (aloud) agentCall("agentSpeak", ["stop", "", ""])
        root.aloud = null
    }
    // The reply as read: its sentences, the current one lit.
    function aloudHtml() {
        var r = aloud
        if (!r) return ""
        var out = []
        for (var i = 0; i < r.sentences.length; i++) {
            var raw = String(r.sentences[i]), br = i > 0 && raw.charAt(0) === "\n"
            var t = raw.trim().replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
            if (br) out.push("<br>")
            if (i === r.index) out.push('<span style="background-color:#5AA9FF; color:#07090B">' + t + '</span>')
            else if (i < r.index) out.push('<span style="color:#6B7680">' + t + '</span>')
            else out.push(t)
        }
        return out.join(" ").replace(/ <br> /g, "<br>")
    }
    function autoKey(o) { return o ? o.address + "/" + o.session : "" }
    function autoPlayOn(o) { return o !== null && autoPlay[autoKey(o)] !== undefined }
    // Switched on, it reads what comes after the newest event shown now.
    function setAutoPlay(o, on) {
        if (!o) return
        var a = {}
        for (var k in autoPlay) a[k] = autoPlay[k]
        if (on) {
            var evs = agentEventsList
            a[autoKey(o)] = evs.length > 0 ? evs[evs.length - 1].seq : 0
        } else {
            delete a[autoKey(o)]
            stopReading()
        }
        root.autoPlay = a
        savePref("agent_autoplay", JSON.stringify(a))
    }
    // New events of the open session: its new replies queued, once, in order.
    function heardEvents(events) {
        var k = autoKey(agentOpen)
        if (!events || events.length === 0 || autoPlay[k] === undefined) return
        var last = autoPlay[k], q = speakQueue.slice(), newest = last
        for (var i = 0; i < events.length; i++) {
            var e = events[i]
            if (e.kind === "partial" || !(e.seq > last)) continue
            newest = Math.max(newest, e.seq)
            var t = replyText(e)
            if (t !== "") q.push({ key: k + "/" + e.seq, text: t })
        }
        if (newest === last) return
        var a = {}
        for (var kk in autoPlay) a[kk] = autoPlay[kk]
        a[k] = newest
        root.autoPlay = a
        root.speakQueue = q
        savePref("agent_autoplay", JSON.stringify(a))
    }
    // On the view's tick: notices a aloud ending, and starts the next.
    function pumpSpeech() {
        if (!aloud && speakQueue.length === 0) return
        if (aloud) {
            if (aloud.paused) return
            var st = unwrap(callCore("agentSpeak", ["state", "", ""]))
            if (st && st.speaking) return
            // That sentence is said: the next, or the reply is done.
            if (aloud.index + 1 < aloud.sentences.length) {
                setReading({ index: aloud.index + 1 })
                sayCurrent()
                return
            }
            root.aloud = null
        }
        if (speakQueue.length > 0) {
            var next = speakQueue[0]
            root.speakQueue = speakQueue.slice(1)
            startReading(next.key, next.text)
        }
    }

    function keptWhen(ms) {
        var d = new Date(ms)
        return (new Date().toDateString() === d.toDateString() ? "" : Qt.formatDate(d, "d MMM") + " ") + Qt.formatTime(d, "HH:mm")
    }
    // Go's zero time (year 1), a session with nothing yet, is no time at all.
    function epoch(s) { var t = Date.parse(s || ""); return isNaN(t) || t <= 0 ? 0 : t }
    function clock(ms) {
        if (!ms) return ""
        var d = new Date(ms), now = new Date()
        var hm = ("0" + d.getHours()).slice(-2) + ":" + ("0" + d.getMinutes()).slice(-2)
        return d.toDateString() === now.toDateString() ? hm : (d.getDate() + "." + (d.getMonth() + 1) + ". " + hm)
    }
    function summarise(input) {
        if (!input) return ""
        // AskUserQuestion: what it asks, not its JSON.
        if (Array.isArray(input.questions)) return input.questions.map(function(q) { return q.question }).join("  ·  ")
        var ks = ["command", "file_path", "pattern", "path", "url", "query", "description", "prompt"]
        for (var i = 0; i < ks.length; i++) if (input[ks[i]]) return String(input[ks[i]])
        return JSON.stringify(input).slice(0, 200)
    }
    function contextLabel(used, win) {
        if (!used || !win) return ""
        return Math.min(100, Math.floor(used * 100 / win)) + "% of " + (win >= 1000000 ? (win / 1000000) + "M" : (win / 1000) + "k")
    }
    function shortModel(m) { return String(m || "").replace(/^claude-/, "").replace("[", " ").replace("]", "").replace(/-\d{8}$/, "") }

    // The conversation as rows, with the same rules as the Android app
    // (AgentChat.kt): which prompts are open, answered, or orphaned by a
    // process that stopped; history only before the first kept event.
    function chatItems() {
        var evs = agentEventsList, out = []
        var answers = {}, lastStop = -1
        for (var i = 0; i < evs.length; i++) {
            var e = evs[i]
            if (e.kind === "answer" && e.data) answers[e.data.prompt] = (e.data.answers
                ? "answered: " + Object.keys(e.data.answers).map(function(k) { return e.data.answers[k] }).join("; ")
                : (e.data.allow ? "allowed" : "denied")) + (e.by ? " from " + e.by : "")
            if (e.kind === "stopped") lastStop = e.seq
        }
        var first = 0
        for (i = 0; i < evs.length; i++) if (epoch(evs[i].time)) { first = epoch(evs[i].time); break }
        // Only above the session's own first event (the phone's rule): above
        // a later one, the transcript's turns from after the agent took it
        // over would show again as "earlier".
        var fromStart = evs.length === 0 || evs[0].seq <= 1
        for (i = 0; fromStart && i < agentEarlier.length; i++) {
            var h = agentEarlier[i], ht = epoch(h.time)
            if (first && ht >= first) continue
            out.push({ key: "h" + i, seq: 0, kind: h.role === "user" ? "you" : "said", earlier: true, text: h.text, time: ht, by: "" })
        }
        var per = {}
        function add(e, item) {
            per[e.seq] = (per[e.seq] || 0) + 1
            item.key = "e" + e.seq + "-" + per[e.seq]
            item.seq = e.seq
            item.time = epoch(e.time)
            item.earlier = false
            out.push(item)
        }
        // A voice note shows until its turn arrives, as its latest state
        // (the phone's AgentChat).
        var sentIds = {}, lastVoice = {}
        for (i = 0; i < evs.length; i++) {
            if (evs[i].kind === "message" && evs[i].data && evs[i].data.id) sentIds[evs[i].data.id] = true
            if (evs[i].kind === "voice" && evs[i].data) lastVoice[evs[i].data.id] = evs[i].seq
        }
        for (i = 0; i < evs.length; i++) {
            e = evs[i]
            var d = e.data || {}
            // A turn the agent's harness started itself (a heartbeat, a chat
            // bridge) is labelled by where it came from, not as yours.
            if (e.kind === "message") {
                // A goal's first turn carries the agent's instructions before
                // the owner's words: shown as a chip and the words, once.
                var ge = goalEnvelope(d.text || "")
                add(e, { kind: "you", text: ge ? ge.rest : (d.text || ""), goal: ge ? ge.title : "", by: e.by || "", voice: !!d.voice, outside: !!d.outside })
            }
            else if (e.kind === "voice" && !sentIds[d.id] && lastVoice[d.id] === e.seq)
                add(e, { kind: "voicenote", id: d.id, error: d.status === "failed", text: d.error || "" })
            else if (e.kind === "stopped") add(e, { kind: "note", text: "asleep; the next message wakes it" })
            else if (e.kind === "restarted") add(e, { kind: "note", text: "restarted" + (e.by ? " from " + e.by : "") })
            // A fresh conversation (ADR-072): what is above it, the model no longer has.
            else if (e.kind === "new_conversation") add(e, { kind: "note", text: "— new conversation —" + (e.by ? " from " + e.by : "") + (d.archived ? "; its folder cleared" : "") })
            else if (e.kind === "setting" && d.fresh_by_agents !== undefined)
                add(e, { kind: "note", text: (d.fresh_by_agents ? "other agents may start it fresh" : "only its owner starts it fresh") + (e.by ? " from " + e.by : "") })
            else if (e.kind === "task") add(e, { kind: "note", text: taskNote(d.id || "", d.state || "", d.summary || "") })
            else if (e.kind === "renamed") add(e, { kind: "note", text: "renamed (was " + (d.from || "") + ")" + (e.by ? " from " + e.by : "") })
            else if (e.kind === "caged") add(e, { kind: "note", text: cagedNote(d, e.by) })
            else if (e.kind === "setting" && d.auto_approve !== undefined)
                add(e, { kind: "note", text: (d.auto_approve ? "auto-approve on" : "auto-approve off") + (e.by ? " from " + e.by : "") })
            else if (e.kind === "setting" && d.model !== undefined) add(e, { kind: "note", text: modelNote(d, e.by) })
            else if (e.kind === "setting" && (d.skills !== undefined || d.responsibilities !== undefined)) add(e, { kind: "note", text: rolesNote(d, e.by) })
            else if (e.kind === "claude") {
                if (d.type === "assistant" && d.message && d.message.content) {
                    var c = d.message.content
                    for (var j = 0; j < c.length; j++) {
                        if (c[j].type === "text" && String(c[j].text).trim() !== "") add(e, { kind: "said", text: String(c[j].text).trim() })
                        else if (c[j].type === "tool_use") add(e, { kind: "tool", text: c[j].name + "  " + summarise(c[j].input) })
                    }
                } else if (d.type === "user" && d.message && Array.isArray(d.message.content)) {
                    c = d.message.content
                    for (j = 0; j < c.length; j++) {
                        if (c[j].type !== "tool_result") continue
                        var t = typeof c[j].content === "string" ? c[j].content
                              : (Array.isArray(c[j].content) ? c[j].content.map(function(x) { return x.text || "" }).join("\n") : "")
                        add(e, { kind: "output", text: t, error: !!c[j].is_error })
                    }
                } else if (d.type === "control_request" && d.request && d.request.subtype === "can_use_tool") {
                    var ans = answers[d.request_id] || (lastStop > e.seq ? "the session stopped before it was answered" : "")
                    if (d.request.tool_name === "AskUserQuestion") {
                        add(e, { kind: "question", id: d.request_id, tool: d.request.tool_name, text: summarise(d.request.input),
                                 qjson: JSON.stringify((d.request.input && d.request.input.questions) || []),
                                 open: ans === "", answer: ans })
                    } else
                    add(e, { kind: "prompt", id: d.request_id, tool: d.request.tool_name,
                             text: summarise(d.request.input), description: d.request.description || "",
                             open: ans === "", answer: ans })
                } else if (d.type === "result") {
                    var note = d.subtype === "success" ? "done" : String(d.subtype).replace(/_/g, " ")
                    if (d.total_cost_usd !== undefined) note += "  ·  $" + Number(d.total_cost_usd).toFixed(3)
                    add(e, { kind: "note", text: note })
                }
            }
        }
        return out
    }

    // Updates the model in place where it can: rows are only ever appended or
    // changed (a prompt being answered), so the view keeps its place. History
    // arriving after the events is the one case that rebuilds it.
    property int rebuilds: 0   // for the harness: a stream alone must not rebuild
    function rebuildChat() {
        root.rebuilds++
        var items = chatItems()
        var i = 0
        for (; i < chatModel.count && i < items.length; i++) {
            if (chatModel.get(i).key !== items[i].key) break
            var same = chatModel.get(i).blob === JSON.stringify(items[i])
            if (!same) chatModel.set(i, row(items[i]))
        }
        // Only what changed goes: clearing all of it threw the reader's place away
        // for a change at the end.
        if (i < chatModel.count) chatModel.remove(i, chatModel.count - i)
        for (; i < items.length; i++) chatModel.append(row(items[i]))
        // A jump is not DONE until the session has caught up. The core replays a widened
        // tail in batches, and a rebuild during the replay either clears and re-appends the
        // model or scrolls to the end - so a position set mid-replay is thrown away and the
        // reader lands at the bottom. It worked about half the time live (2026-10-10).
        // While the replay runs, the row is lit and the jump stays ARMED; the final
        // position and the clear happen once agentCaughtUp turns true.
        if (root.jumpTo > 0) {
            var at = -1
            for (i = 0; i < chatModel.count; i++) {
                if (chatModel.get(i).earlier || chatModel.get(i).seq !== root.jumpTo) continue
                at = i
                break
            }
            if (at >= 0) {
                // The one scroll done in code that is not following the end: somebody
                // asked for this message.
                root.chatStick = false
                root.agentLit = chatModel.get(at).seq
                litTimer.restart()
                if (!root.agentCaughtUp) {
                    root.jumpPending = true
                    Qt.callLater(function() { chatList.positionViewAtIndex(at, ListView.Center) })
                    return
                }
                // Read BEFORE clearing: asking isQuietJump after `jumpTo = 0` is asking
                // about 0, and the quiet branch could never be taken at all.
                var wasQuiet = isQuietJump(root.jumpTo)
                var settled = chatModel.get(at).seq
                root.jumpQuietFor = 0
                root.jumpTo = 0
                root.jumpPending = false
                root.jumpSettled = settled
                root.jumpSettledCaught = root.agentCaughtUp
                Qt.callLater(function() {
                    chatList.positionViewAtIndex(at, wasQuiet ? ListView.End : ListView.Center) })
                return
            }
        }
        if (root.jumpToId !== "") {
            var jat = -1
            for (i = 0; i < chatModel.count; i++) {
                if (!isJumpRow(chatModel.get(i), root.jumpToId)) continue
                jat = i
                break
            }
            if (jat >= 0) {
                root.chatStick = false
                root.agentLit = chatModel.get(jat).seq
                litTimer.restart()
                if (!root.agentCaughtUp) {
                    root.jumpPending = true
                    Qt.callLater(function() { chatList.positionViewAtIndex(jat, ListView.Center) })
                    return
                }
                var settledId = chatModel.get(jat).seq
                root.jumpToId = ""
                root.jumpRef = ""
                root.jumpPending = false
                root.jumpSettled = settledId
                root.jumpSettledCaught = root.agentCaughtUp
                Qt.callLater(function() { chatList.positionViewAtIndex(jat, ListView.Center) })
                return
            }
            // Not in the tail, and the session is not still arriving: reach back with
            // the search the view already has, rather than a second jump path.
            if (root.jumpRef !== "" && root.agentCaughtUp) jumpToTaskMessage()
        }
        // Never follow the end while a jump is still settling: THAT is what put the reader
        // at the bottom during the replay.
        if (root.followingEnd(root.chatStick)) root.followEnd()
    }

    // Search: the whole conversation, on the agent's machine; the core does it
    // in the background and pumpSearch reads the answer.
    property bool searchOpen: false
    property bool searchBusy: false
    property var searchFound: null
    property real jumpTo: 0
    // A jump to a TASK's message, which is a different thing from jumpTo: the task
    // ref's second half is the message id, and the event that carried it has that id,
    // so the match is on the id and not on a sequence.
    property string jumpToId: ""
    property string jumpRef: ""
    property bool jumpViaSearch: false
    // The message id out of a task ref ("machine/session:messageId"). A ref with no
    // colon is not one, and the jump is then simply not armed.
    function taskMessageId(ref) {
        var s = String(ref || "")
        var i = s.lastIndexOf(":")
        return i > 0 ? s.slice(i + 1) : ""
    }
    // The query that reaches a message outside the loaded tail. The agent stores the
    // task id in the message it sends, so this is the string it can be found by.
    function taskSearchQuery(ref) { return ref ? "[shrooms task " + ref : "" }
    // Is this model row the task's message? Pure, so the harness pins it: the async
    // load around the jump is not something the harness can wait for.
    function isJumpRow(r, id) { return !!r && !r.earlier && id !== "" && r.pid === id }
    // The search fallback fires only once the session is caught up, so it cannot race
    // a message that is still arriving - the view already tracks that as agentCaughtUp.
    // The seq a QUIET jump was armed for: "load them" keeps the reader where they
    // were, not lit. A plain flag was not enough - "load them" set it, its own jump
    // never matched, and the flag stayed set, so the NEXT jump (tapping a task) took
    // the quiet branch and lit nothing and moved nothing. The reviewer's live pass:
    // "nothing is lit, nothing moves" (2026-10-10). Keyed to its seq, a stale one
    // cannot swallow a different jump. Pure, so the harness pins it.
    property real jumpQuietFor: 0
    // The race, made visible: a jump is PENDING while the core is still replaying, and
    // what it settled to - with whether the session had caught up when it did. A settle
    // mid-replay is the bug.
    property bool jumpPending: false
    // May the view follow the end? `stick` is the caller's own intent. NOT while a jump is
    // armed or pending: the replay appends rows, every one grows contentHeight, the list
    // touches its end, atYEnd turns chatStick back on - and the reader is carried to the
    // bottom. That is the second half of the race and it is in the LISTVIEW, not in
    // rebuildChat (2026-10-10). ONE place, so there is one thing to pin, and the harness
    // pins it because it has no real list geometry.
    function followingEnd(stick) {
        return !!stick && !root.jumpPending && root.jumpTo === 0 && root.jumpToId === ""
    }
    property real jumpSettled: 0
    property bool jumpSettledCaught: false
    function isQuietJump(seq) { return root.jumpQuietFor !== 0 && root.jumpQuietFor === seq }
    property real agentLit: 0
    property var reading: null
    function runSearch(q) {
        q = String(q || "").trim()
        if (q === "" || !agentOpen) return
        var r = agentCall("agentSearch", [agentOpen.address, agentOpen.session, q])
        if (r === null) return
        root.searchBusy = true
        root.searchFound = null
    }
    function pumpSearch() {
        if (!searchBusy) return
        var r = unwrap(callCore("agentSearched", []))
        if (!r || !r.done) return
        root.searchBusy = false
        if (r.error) { root.said = "search: " + r.error; root.saidBad = true; return }
        root.searchFound = r.found || []
        if (root.jumpViaSearch) {
            root.jumpViaSearch = false
            var hit = bestHit(root.searchFound, root.jumpRef)
            if (hit) root.openFound(hit)
            else { root.said = "no message found for " + root.jumpRef; root.saidBad = true
                   root.jumpPending = false }
        }
    }
    // What tailReaching does on the phone (AgentChat.kt).
    // Earlier events loaded at a time, scrolled up to and asked for: the whole
    // of a long session took minutes over the mesh (the phone's AgentChat).
    readonly property int moreEvents: 150
    function moreTail(firstSeq, lastSeq) { return lastSeq - firstSeq + 1 + moreEvents }
    function moreLabel(notLoaded) {
        return "— " + notLoaded + " earlier events not loaded · " + (notLoaded <= moreEvents ? "load them" : "load " + moreEvents + " more") + " —"
    }
    function loadMore() {
        var evs = agentEventsList
        if (!agentOpen || evs.length === 0) return
        var first = evs[0].seq, last = evs[evs.length - 1].seq
        var h = { address: agentOpen.address, name: agentOpen.name, mesh: agentOpen.mesh }
        // FRESH for the same reason as openFound: "load them" widens the tail, and a wider
        // POSITIVE tail is ignored while the core keeps a copy - so the earlier events never
        // arrived and the button looked like it did nothing. A tail of 0 ("all") is already
        // absolute and stays positive.
        openSession(h, agentOpen.session, first - 1 <= moreEvents ? 0 : moreTail(first, last), true)
        root.jumpQuietFor = first
        root.jumpTo = first
    }
    function tailReaching(current, lastSeq, seq) {
        return current === 0 ? 0 : Math.max(current, lastSeq - seq + 1 + 20)
    }
    // The task's message was not in the loaded tail, so ask the agent for it. The
    // first hit is opened with the search's own path (openFound), which widens the
    // tail to reach it - one jump path, not two.
    function jumpToTaskMessage() {
        if (root.jumpRef === "") return
        root.jumpToId = ""
        root.jumpViaSearch = true
        root.searchOpen = true
        runSearch(taskSearchQuery(root.jumpRef))
    }
    // The hit that IS the task arriving, not a later mention of it: the agent's own
    // message starts "[shrooms task <id> from". The live pass landed on the newest
    // follow-up instead (2026-10-10). Falls back to the first hit, as before. Pure.
    function bestHit(hits, ref) {
        var want = "[shrooms task " + String(ref || "") + " from"
        for (var i = 0; i < (hits || []).length; i++) {
            if (String((hits[i] && hits[i].snippet) || "").indexOf(want) === 0) return hits[i]
        }
        return (hits && hits.length > 0) ? hits[0] : null
    }
    function openFound(f) {
        if (!f.seq) { root.reading = f; readingDialog.open(); return }
        root.searchOpen = false
        var evs = agentEventsList
        var first = evs.length > 0 ? evs[0].seq : Infinity
        // Pending BEFORE the reopen: between openSession and `jumpTo = f.seq` the list is
        // already growing, and nothing may follow the end in that window either.
        root.jumpPending = true
        if (f.seq < first) {
            var lastSeq = Math.max(agentInfo ? (agentInfo.last_seq || 0) : 0, evs.length > 0 ? evs[evs.length - 1].seq : 0)
            var h = { address: agentOpen.address, name: agentOpen.name, mesh: agentOpen.mesh }
            // FRESH, and it is the whole fix: the core's Hub::watch shows the KEPT copy of a
            // session and only asks for events after it, so a LARGER POSITIVE tail is ignored
            // while a copy is kept - the widening did nothing, the window came back the same,
            // and jumpTo wanted a seq that was never loaded (205 rebuilds on the reviewer's
            // live trace). A negative tail says "without the copy": the core forgets it and
            // replays the tail. Verified live - the tap then opened centred and lit on the
            // arrival message, ~950 events back.
            openSession(h, agentOpen.session, tailReaching(agentTailNow, lastSeq, f.seq), true)
        }
        root.jumpTo = f.seq
        rebuildChat()
    }
    Timer { id: litTimer; interval: 4000; onTriggered: root.agentLit = 0 }
    // "[shrooms goal ID: TITLE]\n[This is a goal …]\n\n" before the owner's
    // words (agent goals.go, goalHeader): the title and the words.
    function goalEnvelope(t) {
        var m = /^\[shrooms goal [^\s\]]+: ([^\n]*)\]\n\[This is a goal[^\n]*\]\n\n([\s\S]*)$/.exec(String(t))
        return m ? { title: m[1], rest: m[2] } : null
    }
    function row(it) {
        return { key: it.key, seq: it.seq || 0, kind: it.kind, text: it.text || "", by: it.by || "", time: it.time || 0, goal: it.goal || "",
                 earlier: !!it.earlier, error: !!it.error, pid: it.id || "", tool: it.tool || "",
                 description: it.description || "", open: !!it.open, answer: it.answer || "", qjson: it.qjson || "",
                 voice: !!it.voice, outside: !!it.outside, blob: JSON.stringify(it) }
    }

    readonly property bool agentWorking: {
        // A kept copy says nothing about now.
        if (agentKept > 0) return false
        if (agentInfo && agentInfo.state === "working") return true
        if (agentStreaming !== "") return true
        var n = agentEventsList.length
        if (n === 0) return false
        var last = agentEventsList[n - 1]
        if (last.kind === "message") return true
        return last.kind === "claude" && last.data && last.data.type !== "result" &&
               !(last.data.type === "control_request")
    }

    // What a message sent while the session works does (ADR-097): "steer"
    // (in at its next step) or "queue" (after its turn); "" where the
    // harness cannot steer. What was just chosen shows until the session
    // list says it too.
    property var whileWorkingChosen: ({})
    readonly property string whileWorkingNow: {
        if (!agentOpen || !agentInfo || !agentInfo.while_working) return ""
        var k = agentOpen.address + "/" + agentOpen.session, c = whileWorkingChosen[k]
        return c !== undefined && c !== agentInfo.while_working ? c : agentInfo.while_working
    }
    function switchWhileWorking() {
        if (!agentOpen || whileWorkingNow === "") return
        var to = whileWorkingNow === "steer" ? "queue" : "steer"
        var r = agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings", JSON.stringify({ while_working: to })])
        if (r === null) return
        var c = Object.assign({}, whileWorkingChosen); c[agentOpen.address + "/" + agentOpen.session] = to; root.whileWorkingChosen = c
        root.said = to === "steer" ? "while it works, your messages go in at its next step" : "while it works, your messages wait for its turn to end"
        root.saidBad = false
    }

    // A message with the files sent alongside it named at the end, by their
    // path on the agent's machine — the same words the phone uses.
    function withAttachments(text, paths) {
        if (paths.length === 0) return text
        return (text === "" ? "" : text + "\n\n") + "Attached from Basecamp (on this machine):\n"
               + paths.map(function(p) { return "- " + p }).join("\n")
    }
    // Through the core's outbox: sent now if the machine answers, later if
    // not, so a message can be written with it unreachable (the phone's Outbox).
    function sendToAgent(text) {
        if (!agentOpen || (text.trim() === "" && agentAttached.length === 0)) return false
        var r = agentAttached.length === 0
            ? agentCall("agentQueue", [agentOpen.address, agentOpen.session, text.trim()])
            : agentCall("agentQueueFiles", [agentOpen.address, agentOpen.session, text.trim(), agentAttached.join("\n")])
        if (r !== null) {
            root.agentAttached = []; root.chatStick = true; refreshOutbox()
            var d = Object.assign({}, drafts); delete d[draftKey(agentOpen)]; root.drafts = d; draftSave.restart()
        }
        return r !== null
    }
    // What is written and not yet sent, for the open session.
    property var agentQueued: []
    property int outboxTick: 0
    function refreshOutbox() {
        var all = unwrap(callCore("agentOutbox", []))
        if (!Array.isArray(all) || !agentOpen) { root.agentQueued = []; return }
        root.agentQueued = all.filter(function(q) { return q.address === agentOpen.address && q.session === agentOpen.session })
    }
    function cancelQueued(id) { agentCall("agentUnqueue", [id]); refreshOutbox() }
    function queuedLabel(q) {
        var host = agentOpen ? agentOpen.name : "the machine"
        return q.error ? "QUEUED · waiting for " + host + " — " + q.error : "QUEUED · sending to " + host + "…"
    }
    function retryVoice(id) {
        if (!agentOpen) return
        agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/voice/" + id + "/retry", ""])
    }
    function localPath(url) {
        var u = String(url)
        return u.indexOf("file://") === 0 ? decodeURIComponent(u.slice(7)) : u
    }
    // Kept by the core at once, and sent with the message through the
    // outbox: a machine that is not there holds up nothing, and loses nothing.
    function attachFile(url) {
        if (!agentOpen) return
        var r = agentCall("agentKeep", [localPath(url)])
        if (r && r.file) root.agentAttached = agentAttached.concat([r.file])
    }
    // A kept file's name as it was: the core keeps it as b-<id>-<name>.
    function attachedName(path) {
        return String(path).split("/").pop().replace(/^b-[0-9a-f]+-[0-9a-f]+-[0-9a-f]+-/, "").replace(/^\d{8}-\d{6}-(\d+-)?/, "")
    }
    // Recording opens a dialog that names the session it is for, with
    // stop-and-send large and cancel apart (the owner, 2026-10-26: the stop
    // square was easy to miss), and, being modal, no other session can be
    // opened under it.
    function toggleRecording() {
        if (!agentOpen || agentTranscribing) return
        if (!agentRecording) startRecording()
        else stopAndSend()
    }
    function startRecording() {
        if (agentCall("agentRecord", ["start", "", "", ""]) !== null) {
            root.recordingFor = { address: agentOpen.address, name: agentOpen.name, session: agentOpen.session }
            root.recordStarted = Date.now()
            root.agentRecording = true
            recordDialog.open()
        }
    }
    function stopAndSend() {
        var to = recordingFor || agentOpen
        root.agentRecording = false
        root.recordingFor = null
        recordDialog.close()
        if (!to) return
        // A voice note goes as a voice note: queued, transcribed on the
        // agent's machine and sent as the turn — nothing to wait for here.
        if (agentCall("agentRecord", ["send", to.address, to.session, ""]) !== null) {
            root.chatStick = true
            refreshOutbox()
        }
    }
    function cancelRecording() {
        agentCall("agentRecord", ["cancel", "", "", ""])
        root.agentRecording = false
        root.recordingFor = null
        recordDialog.close()
    }
    readonly property bool recordDialogOpen: recordDialog.visible
    property double recordStarted: 0
    property double recordNow: 0
    Timer { interval: 500; repeat: true; running: recordDialog.visible; triggeredOnStart: true; onTriggered: root.recordNow = Date.now() }
    function recordClock() {
        var s = Math.max(0, Math.floor((recordNow - recordStarted) / 1000))
        return Math.floor(s / 60) + ":" + ("0" + (s % 60)).slice(-2)
    }
    function shortDir(d) { return String(d || "").replace(/^\/home\/[^\/]+/, "~") }
    // The coding agents a machine runs (GET /v1/harnesses), Claude Code first;
    // an agent too old to list them runs Claude Code alone.
    readonly property var claudeOnly: [ { name: "claude", title: "Claude Code", caps: { approve: true } } ]
    property var harnesses: claudeOnly
    property string nsHarness: "claude"
    function loadHarnesses(h) {
        root.harnesses = claudeOnly
        root.nsHarness = "claude"
        root.cageStatus = null
        root.nsCage = false
        root.cageOpts = { image: "", nix: false, github: false, shared: false }
        root.claudeLogin = null
        if (!h) return
        var r = unwrap(callCore("agentGet", [h.address, "/v1/harnesses"]))
        if (r && r.harnesses && r.harnesses.length > 0) root.harnesses = r.harnesses
        if (r && r.cage && r.cage.available) root.cageStatus = r.cage
        root.claudeLogin = r && r.claude_login ? r.claude_login : null
        root.loginCode = ""
    }
    // This machine's Claude Code login (ADR-081): a machine's, not a
    // session's. Every session there runs on it, caged and sealed ones through
    // the agent's gateway. Logged in from here: the agent runs `claude auth
    // login`, this opens its URL, and the code the sign-in page shows goes
    // back. Absent from an agent too old to report it.
    property var claudeLogin: null
    property string loginCode: ""
    readonly property var loginFlow: claudeLogin && claudeLogin.flow ? claudeLogin.flow : null
    readonly property bool loginNeeded: !!claudeLogin && !claudeLogin.logged_in && !claudeLogin.error
    function loginStart(h) {
        if (!h) return
        var f = agentCall("agentPost", [h.address, "/v1/claude/login", ""])
        if (f === null) return
        root.claudeLogin = Object.assign({}, root.claudeLogin || {}, { flow: f })
        root.loginCode = ""
        if (f.url) openUrl(f.url)
    }
    function loginSend(h) {
        if (!h || !root.loginFlow || root.loginCode.trim() === "") return
        var r = agentCall("agentPost", [h.address, "/v1/claude/login/" + root.loginFlow.id + "/code",
                                        JSON.stringify({ code: root.loginCode.trim() })])
        if (r === null) return
        root.loginCode = ""
        root.claudeLogin = Object.assign({}, r.login || root.claudeLogin || {}, { flow: r.flow })
    }
    function loginPoll(h) {
        if (!h) return
        var r = unwrap(callCore("agentGet", [h.address, "/v1/claude/login"]))
        if (r && r.error === undefined) root.claudeLogin = r
    }
    function loginCancel(h) {
        if (h) agentCall("agentDelete", [h.address, "/v1/claude/login"])
        root.claudeLogin = Object.assign({}, root.claudeLogin || {}, { flow: null })
    }
    // A coding agent this machine does not have installed, offered because a
    // cage brings its own (pi, on a machine with only Basecamp; ADR-094):
    // its sessions are caged, with no choice to make.
    function harnessCagedOnly(name) {
        for (var i = 0; i < harnesses.length; i++) if (harnesses[i].name === name) return !!harnesses[i].caged_only
        return false
    }
    // Cages (docs/agents-in-cages.md): a session in a rootless podman
    // container of its own, offered where the machine has podman.
    property var cageStatus: null
    property bool nsCage: false
    function cageNote(st) {
        if (!st) return ""
        // Caged, in one sentence (docs/agents/cages.md): kept true, so the three
        // choices (not caged, caged, sealed) stay easy to tell apart.
        var what = "your agent, kept in its folder: its project and its own conversations, none of your credentials, other conversations or the rest of your home; the network stays open and its memory and CPUs are limited. For code you do not trust, seal it"
        if (st.error) return what + ". The last build of the image failed: " + st.error
        if (st.building) return what + ". The image is being built (a few minutes)."
        if (!st.ready) return what + ". The image is built with the first one (a few minutes)."
        return what + "."
    }
    // A session that cannot work for want of quota (the agent's `limited`):
    // when it comes back, or why.
    function quotaLabel(lim) {
        if (!lim) return ""
        var until = lim.until ? epoch(lim.until) : 0
        return "QUOTA" + (until ? " · back " + clock(until) : "")
    }
    function cageLabel(sess) { return sess && sess.cage ? "caged" : "" }
    // What a cage is given, chosen in "+ session" and in the cage dialog:
    // its image ("" for the machine's), nix, the GitHub login, the shared
    // folder (ADR-057).
    property var cageOpts: ({ image: "", nix: false, github: false, shared: false, sealed: false })
    function cageBody(o) {
        var b = {}
        if (o && o.image) b.image = o.image
        // Sealed (ADR-045): none of the options that widen a cage.
        if (o && o.sealed) { b.sealed = true; return b }
        if (o && o.nix) b.nix = true
        if (o && o.github) b.github = true
        if (o && o.shared) b.shared = true
        return b
    }
    function imageLabel(img) {
        if (img === "localhost/shrooms-workbench:latest") return "workbench"
        if (img === "localhost/shrooms-workbench:desktop") return "desktop — Xvfb, xdotool, ffmpeg"
        return String(img || "")
    }
    function shortImage(img) { return img === "localhost/shrooms-workbench:latest" ? "workbench" : img === "localhost/shrooms-workbench:desktop" ? "desktop" : String(img || "") }
    // The machine's cage image while it is built: the first cage on a machine
    // waits minutes for about 850 MB, most of it downloaded, and the session
    // looked merely asleep meanwhile (2026-12-16). Asked of the open caged
    // session's machine every 3 s until its image is there.
    property var openCageBuild: null
    property bool openCageReady: false
    property double cageClock: 0
    function pollCageBuild() {
        if (!agentOpen || !agentInfo || !agentInfo.cage) { openCageBuild = null; return }
        var r = unwrap(callCore("agentGet", [agentOpen.address, "/v1/harnesses"]))
        var c = r && r.cage ? r.cage : null
        openCageBuild = c && c.building ? c : null
        openCageReady = !!(c && c.ready)
        cageClock = Date.now()
    }
    function cageBuildLine(b) {
        if (!b) return ""
        var since = b.building_since ? Date.parse(b.building_since) : 0
        var secs = since > 0 ? Math.max(0, Math.round((cageClock - since) / 1000)) : 0
        var mm = Math.floor(secs / 60), ss = secs % 60
        return "Preparing this machine's cage image, the first time only (about 850 MB, most of it downloaded): "
             + (b.build_step || "starting") + (since > 0 ? "  ·  " + mm + ":" + (ss < 10 ? "0" : "") + ss : "")
             + ". Your messages wait and go once it is ready."
    }
    onAgentOpenChanged: { openCageBuild = null; openCageReady = false; Qt.callLater(pollCageBuild) }
    Timer {
        interval: 3000; repeat: true
        running: !!(root.agentOpen && root.agentInfo && root.agentInfo.cage) && !root.openCageReady
        onTriggered: root.pollCageBuild()
    }
    function cageWords(c) {
        return [c.sealed ? "sealed" : "", shortImage(c.image), c.nix ? "nix" : "", c.github ? "GitHub login" : "", c.shared ? "shared folder" : ""].filter(function(x) { return x !== "" }).join(", ")
    }
    function cagedNote(d, by) {
        return (d && d.caged ? "moved into a cage (" + cageWords(d) + ")" : "taken out of its cage") + (by ? " from " + by : "")
    }
    // What "+ session" and taking a conversation over send.
    function sessionBody(fields) {
        var b = Object.assign({}, fields)
        if (nsCage && cageStatus) b.cage = cageBody(cageOpts)
        return JSON.stringify(b)
    }
    // Moving the open session into a cage, changing it, or out of it.
    function askCage() {
        var h = null
        for (var i = 0; i < agentHosts.length; i++) if (agentOpen && agentHosts[i].address === agentOpen.address) h = agentHosts[i]
        root.cageStatus = null
        if (h) {
            var r = unwrap(callCore("agentGet", [h.address, "/v1/harnesses"]))
            if (r && r.cage && r.cage.available) root.cageStatus = r.cage
        }
        var c = agentInfo && agentInfo.cage
        root.cageOpts = c ? { image: c.image, nix: !!c.nix, github: !!c.github, shared: !!c.shared, sealed: !!c.sealed } : { image: "", nix: false, github: false, shared: false, sealed: false }
        settingAt("cage")
    }
    // How fast its model wrote in its last turn (the agent's rate.go).
    function rateLabel(r) {
        if (!(r > 0)) return ""
        return (r >= 100 ? Math.round(r) : Math.round(r * 10) / 10) + " tok/s"
    }
    // A caged session's memory and CPUs, set on its cage where it is.
    function setCageLimits(memory, cpus) {
        if (!agentOpen) return false
        var r = agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/cage/limits",
                                        JSON.stringify({ memory: String(memory || "").trim(), cpus: String(cpus || "").trim() })])
        if (r === null) return false
        if (r.cage) root.agentInfo = Object.assign({}, root.agentInfo || {}, { cage: r.cage })
        root.said = "session " + agentOpen.session + "'s cage: " + (r.cage && r.cage.memory ? r.cage.memory : "the machine's memory")
                    + ", " + (r.cage && r.cage.cpus ? r.cage.cpus + " CPUs" : "the machine's CPUs")
        root.saidBad = false
        return true
    }
    // Files between agents (ADR-048): who the open session takes files from, who
    // asked and was refused, and what it was sent.
    // An allow entry: MACHINE/SESSION, or MACHINE and a star for all of it. Pure.
    function filesValid(entry) { return /^[^\/\s]+\/[^\/\s]+$/.test(String(entry || "").trim()) }
    // The list with entry added once; unchanged when it is there or not an entry. Pure.
    function filesAllow(list, entry) {
        var e = String(entry || "").trim(), l = (list || []).slice()
        if (!filesValid(e) || l.indexOf(e) >= 0) return l
        l.push(e)
        return l
    }
    function filesDeny(list, entry) { return (list || []).filter(function(x) { return x !== entry }) }
    function setAcceptFiles(list) {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings",
                                    JSON.stringify({ accept_files_from: list })]) === null) return false
        Qt.callLater(refreshAgents)
        return true
    }
    function ignoreFileRequest(from) {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings",
                                    JSON.stringify({ ignore_file_request: from })]) === null) return false
        Qt.callLater(refreshAgents)
        return true
    }
    property var droppedFiles: []
    function loadDropped() {
        if (!agentOpen) return
        var r = agentCall("agentGet", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/drop"])
        root.droppedFiles = (r && r.files) ? r.files : []
    }
    function removeDropped(f) {
        if (!agentOpen || !f) return false
        var r = agentCall("agentDelete", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/drop?from="
                                          + encodeURIComponent(f.from) + "&file=" + encodeURIComponent(f.name)])
        loadDropped()
        return r !== null
    }
    function sizeLabel(n) { return n >= 1048576 ? (n / 1048576).toFixed(1) + " MB" : n >= 1024 ? (n / 1024).toFixed(1) + " kB" : n + " bytes" }
    function openFiles() { loadDropped(); filesDialog.open() }
    // A sealed session's whole outbox, packed by its machine's agent (never
    // following a link) and sent as the session to MACHINE/SESSION (ADR-048).
    function sendOutbox(to) {
        if (!agentOpen || !filesValid(to)) return false
        var r = agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/outbox/send",
                                        JSON.stringify({ to: String(to).trim() })])
        if (r === null) return false
        root.said = r.result || "sent"
        root.saidBad = false
        return true
    }

    // Which of its machine's meshes the open session is there for (ADR-049):
    // from any other it does not exist. None ticked is every mesh.
    property var machineMeshes: []
    property var meshesPicked: []
    function openMeshes() {
        if (!agentOpen) return
        var r = agentCall("agentGet", [agentOpen.address, "/v1/meshes"])
        root.machineMeshes = (r && r.meshes) ? r.meshes : []
        root.meshesPicked = (agentInfo && agentInfo.meshes) ? agentInfo.meshes.slice() : []
        settingAt("meshes")
    }
    // Ticking a mesh on or off: the picked list in the machine's order. Pure.
    function meshesToggle(all, picked, m) {
        var on = (picked || []).indexOf(m) >= 0
        return (all || []).filter(function(x) { return x === m ? !on : (picked || []).indexOf(x) >= 0 })
    }
    function saveMeshes() {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings",
                                    JSON.stringify({ meshes: root.meshesPicked })]) === null) return false
        Qt.callLater(refreshAgents)
        return true
    }

    // The caged agents the open session takes tasks from by name (ADR-070):
    // the whole list. Their held tasks start.
    function setAcceptCagedFrom(list) {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings",
                                    JSON.stringify({ accept_caged_from: list })]) === null) return false
        Qt.callLater(refreshAgents)
        return true
    }
    // Rejects the tasks held from one caged agent, and its asker is told.
    function declineTasksFrom(from) {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings",
                                    JSON.stringify({ decline_tasks_from: from })]) === null) return false
        Qt.callLater(refreshAgents)
        return true
    }
    // The held tasks, one entry per cage: allowing or declining acts on all of a cage's.
    function cagedAsks(info) {
        var by = {}, out = []
        var list = info && info.task_requests ? info.task_requests : []
        for (var i = 0; i < list.length; i++) {
            var a = list[i]
            if (!by[a.from]) { by[a.from] = { from: a.from, titles: [] }; out.push(by[a.from]) }
            by[a.from].titles.push(a.title || a.task)
        }
        return out
    }
    // Whether the open session takes tasks from every caged agent.
    function setAcceptCaged(on) {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings", JSON.stringify({ accept_caged: on })]) === null) return false
        root.said = on ? "session " + agentOpen.session + " takes tasks from caged agents" : "session " + agentOpen.session + " takes no tasks from caged agents"
        root.saidBad = false
        Qt.callLater(refreshAgents)
        return true
    }
    function cageOpenSession(caged) {
        if (!agentOpen) return false
        var body = JSON.stringify({ cage: caged ? cageBody(cageOpts) : null })
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/cage", body]) === null) return false
        root.said = caged ? "session " + agentOpen.session + " is in a cage from its next message" : "session " + agentOpen.session + " is out of its cage"
        root.saidBad = false
        Qt.callLater(refreshAgents)
        return true
    }
    function harnessApproves(name) {
        for (var i = 0; i < harnesses.length; i++) if (harnesses[i].name === name) return !!(harnesses[i].caps && harnesses[i].caps.approve)
        return false
    }
    function harnessLabel(h) { return (!h || h === "claude") ? "" : h }
    function createSession(host, name, dir, auto) {
        var r = agentCall("agentPost", [host.address, "/v1/sessions",
            sessionBody({ name: name, dir: dir, harness: nsHarness, auto_approve: auto && harnessApproves(nsHarness) })])
        return r !== null
    }
    function loadConversations(h) {
        root.conversations = []
        root.conversationsProblem = ""
        root.conversationsLoaded = false
        if (!h) return
        var r = unwrap(callCore("agentGet", [h.address, "/v1/conversations?limit=15"]))
        if (r && r.conversations) { root.conversations = r.conversations; root.conversationsLoaded = true }
        else root.conversationsProblem = (r && (r.detail || r.error)) || "the agent does not list conversations — update shrooms-agent"
    }
    // A session name from the directory the conversation ran in, unique on
    // that machine.
    function nameFor(h, conv) {
        var base = String(conv.dir || "conversation").split("/").pop().replace(/[^a-zA-Z0-9._-]/g, "-").replace(/^[^a-zA-Z0-9]+/, "") || "conversation"
        base = base.slice(0, 40)
        var taken = {}
        for (var i = 0; i < h.sessions.length; i++) taken[h.sessions[i].name] = true
        var name = base, n = 2
        while (taken[name]) name = base + "-" + (n++)
        return name
    }
    function takeOver(h, conv) {
        var name = nameFor(h, conv)
        var r = agentCall("agentPost", [h.address, "/v1/sessions",
                          sessionBody({ name: name, resume: conv.id, auto_approve: nsAuto.checked })])
        if (r === null) return
        root.agentCreating = false
        refreshAgents()
        openSession(h, name)
    }
    function stopTerminal(h, pid) {
        if (agentCall("agentPost", [h.address, "/v1/terminals/" + pid + "/stop", ""]) !== null) {
            root.said = "stopped the terminal's claude"
            root.saidBad = false
            Qt.callLater(function() { root.loadConversations(h) })
        }
    }
    // Uploads and voice notes finish in the core's own time: picked up here.
    function pumpJobs() {
        // The outbox and the jobs about once a second while something moves
        // (the poll's 300 ms); while nothing does, every third tick. With
        // the core's events they come when they change (coreChanged).
        root.outboxTick = (outboxTick + 1) % 3
        if (outboxTick !== 0 && !agentBusy) return
        if (outboxTick === 0) refreshOutbox()
        if (coreEvents && agentSending === "" && !agentTranscribing && !agentRecording) return
        readJobs()
    }
    function readJobs() {
        var r = unwrap(callCore("agentJobs", []))
        if (!r || !r.jobs) return
        root.agentRecording = !!r.recording
        var sending = [], transcribing = false
        for (var i = 0; i < r.jobs.length; i++) {
            var j = r.jobs[i]
            if (j.state === "pending") {
                if (j.kind === "upload") sending.push(j.name)
                else transcribing = true
                continue
            }
            if (agentJobsSeen[j.id]) continue
            agentJobsSeen[j.id] = true
            if (j.state === "failed") { root.said = j.name + ": " + j.error; root.saidBad = true; continue }
            if (j.kind === "upload" && j.path) root.agentAttached = agentAttached.concat([j.path])
            if (j.kind === "voice" && j.text) composer.text = composer.text.trim() === "" ? j.text : composer.text.trim() + " " + j.text
        }
        root.agentSending = sending.join(", ")
        root.agentTranscribing = transcribing
    }
    function answerPrompt(id, allow) {
        if (!agentOpen) return
        agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/prompts/" + id,
                                JSON.stringify({ allow: allow })])
    }
    // A question from the model (AskUserQuestion): what has been picked or
    // typed so far, per prompt and question, kept here so a row rebuilt by
    // arriving events does not lose it. The rules are the phone's
    // (AgentChat.answersFor): picks in the order offered, joined by ", ";
    // typed words in their place; nothing sent until every question has one.
    property var qPicked: ({})
    property var qTyped: ({})
    function pickOption(pid, question, label, multi) {
        var all = Object.assign({}, qPicked)
        var mine = Object.assign({}, all[pid] || {})
        var cur = (mine[question] || []).slice()
        var at = cur.indexOf(label)
        if (multi) { if (at >= 0) cur.splice(at, 1); else cur.push(label) }
        else cur = [label]
        mine[question] = cur
        all[pid] = mine
        root.qPicked = all
        typeAnswer(pid, question, "")
    }
    function typeAnswer(pid, question, text) {
        var all = Object.assign({}, qTyped)
        var mine = Object.assign({}, all[pid] || {})
        mine[question] = text
        all[pid] = mine
        root.qTyped = all
    }
    function isPicked(pid, question, label) {
        var p = (qPicked[pid] || {})[question] || []
        return p.indexOf(label) >= 0
    }
    function questionAnswers(pid, questions) {
        var out = {}
        for (var i = 0; i < questions.length; i++) {
            var q = questions[i]
            var t = String((qTyped[pid] || {})[q.question] || "").trim()
            var picked = (qPicked[pid] || {})[q.question] || []
            var p = (q.options || []).map(function(o) { return o.label }).filter(function(l) { return picked.indexOf(l) >= 0 })
            if (t !== "") out[q.question] = t
            else if (p.length > 0) out[q.question] = p.join(", ")
            else return null
        }
        return out
    }
    function answerQuestion(pid, questions) {
        var a = questionAnswers(pid, questions)
        if (!a || !agentOpen) return false
        return agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/prompts/" + pid,
                                       JSON.stringify({ allow: true, answers: a })]) !== null
    }

    // Starred sessions: first, from every machine, by name (the phone's
    // starredFirst). The star is kept on the agent, so the phone shows it too.
    readonly property var starredSessions: {
        var out = []
        for (var i = 0; i < shownHosts.length; i++) {
            var ss = shownHosts[i].sessions || []
            for (var j = 0; j < ss.length; j++) if (ss[j].starred) out.push({ host: shownHosts[i], sess: ss[j] })
        }
        out.sort(function(a, b) { return a.sess.name === b.sess.name ? (a.host.name < b.host.name ? -1 : 1) : (a.sess.name < b.sess.name ? -1 : 1) })
        return out
    }
    function unstarred(h) { return (h.sessions || []).filter(function(x) { return !x.starred }) }
    // Inactive: nothing for inactiveMs, not starred, not working or waiting.
    // Shown last and folded, not closed: a session you haven't spoken to for
    // days is still there, running, and comes back up the moment it does
    // anything (the phone's splitInactive).
    property double inactiveMs: 3 * 24 * 3600 * 1000
    property bool showInactive: false
    function isInactive(s, limitMs) {
        if (!s || s.starred || s.state === "waiting" || s.state === "working") return false
        var t = epoch(s.last_time)
        return t > 0 && nowMs - t > (limitMs || inactiveMs)
    }
    // From the inactive list rather than from the clock: a group whose names
    // depended on nowMs re-read them on every round, and the list lost its
    // scroll position on a refresh (the harness's HOSTSCROLL, 2026-12-13).
    function listed(h) {
        var gone = root.inactiveByKey, k = hostKey(h) + "\t"
        return (h.sessions || []).filter(function(x) { return !x.starred && !gone[k + x.name] })
    }
    readonly property var inactiveSessions: {
        var out = []
        for (var i = 0; i < shownHosts.length; i++) {
            var ss = shownHosts[i].sessions || []
            for (var j = 0; j < ss.length; j++) if (isInactive(ss[j])) out.push({ host: shownHosts[i], sess: ss[j] })
        }
        out.sort(function(a, b) { return a.sess.name === b.sess.name ? (a.host.name < b.host.name ? -1 : 1) : (a.sess.name < b.sess.name ? -1 : 1) })
        return out
    }
    function setStarred(h, name, on) {
        // Shown at once; the agent's answer is the next refresh's.
        var hs = agentHosts.map(function(x) {
            if (x.address !== h.address) return x
            var c = Object.assign({}, x)
            c.sessions = (x.sessions || []).map(function(y) { return y.name === name ? Object.assign({}, y, { starred: on }) : y })
            return c
        })
        root.agentHosts = hs
        agentCall("agentPost", [h.address, "/v1/sessions/" + name + "/settings", JSON.stringify({ starred: on })])
    }

    function setAutoApprove(on) {
        if (!agentOpen) return
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings",
                                    JSON.stringify({ auto_approve: on })]) !== null) refreshAgents()
    }

    ListModel { id: chatModel }

    // What deleting a session in this state does, in words: the same as the
    // phone's (Agents.kt, deleteSessionText).
    function deleteSessionText(state) {
        var t = "This stops the session and removes it from the list. The Claude Code conversation itself is kept on that machine, and can be continued again from \"+ session\"."
        if (state === "working") t += "\n\nIt is working right now: that turn will be cut off."
        if (state === "waiting") t += "\n\nIt is waiting for an answer to a permission prompt, which will be dropped."
        return t
    }
    // Ends the turn running now, as Esc does in Claude Code's terminal; the
    // session stays and takes the next message.
    function stopTurn() {
        if (!agentOpen) return
        agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/interrupt", ""])
    }
    // For a process that stop does not reach — a request hanging on a dropped
    // connection. Only this session's; the others on the machine go on.
    function askRestart() { restartDialog.open() }
    // A fresh conversation (ADR-072), and whether other agents may ask for one.
    function askFresh() { settingAt("fresh") }
    function freshOpenSession() {
        if (!agentOpen) return false
        var r = agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/new", ""])
        if (r === null) return false
        root.said = "session " + agentOpen.session + " starts fresh with the next message" + (r && r.archived ? "; its folder was cleared" : "")
        root.saidBad = false
        return true
    }
    function setFreshByAgents(on) {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings", JSON.stringify({ fresh_by_agents: on })]) === null) return false
        root.said = on ? "other agents may start " + agentOpen.session + " fresh" : "only you start " + agentOpen.session + " fresh"
        root.saidBad = false
        Qt.callLater(refreshAgents)
        return true
    }
    function restartOpenSession() {
        if (!agentOpen) return false
        if (agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/restart", ""]) === null) return false
        root.said = "restarted session " + agentOpen.session
        root.saidBad = false
        return true
    }
    // Renamed — here, from the phone, or from another Basecamp: the copy kept
    // here, the queued messages, what was read and auto-play move with it,
    // and the session opens again under its new name.
    function askRename() { renameField.text = agentOpen ? agentOpen.session : ""; settingAt("name") }
    function renameOpenSession(to) {
        to = String(to || "").trim()
        if (!agentOpen || to === "" || to === agentOpen.session) return false
        var path = "/v1/sessions/" + agentOpen.session + "/rename"
        if (agentCall("agentPost", [agentOpen.address, path, JSON.stringify({ name: to })]) === null) return false
        root.said = "renamed session " + agentOpen.session + " to " + to
        root.saidBad = false
        renamedTo(to)
        return true
    }
    // The model a session runs on (the agent's model setting): typed, or picked
    // from those its machine's sessions of the same harness run on.
    property var modelsSeen: []
    function askModel() {
        if (!agentOpen) return
        var i = agentInfo || {}
        modelField.text = i.model_setting || i.model || ""
        var seen = {}, out = []
        var r = unwrap(callCore("agentGet", [agentOpen.address, "/v1/sessions"]))
        var ss = r && r.sessions ? r.sessions : []
        for (var k = 0; k < ss.length; k++) {
            if ((ss[k].harness || "claude") !== (i.harness || "claude")) continue
            var ms = [ss[k].model, ss[k].model_setting]
            for (var j = 0; j < ms.length; j++)
                if (ms[j] && ms[j] !== "<synthetic>" && !seen[ms[j]]) { seen[ms[j]] = true; out.push(ms[j]) }
        }
        out.sort()
        // A pi session on this machine can run on AI Gateway's models
        // (ADR-094): "basecamp/<connector>/<model>", offered first.
        root.gatewayNote = ""
        root.gatewayOffered = (i.harness === "pi") && root.isHere(agentOpen)
        if (root.gatewayOffered) {
            var g = unwrap(callCore("aiGateway", []))
            root.gatewaySet = !!(g && g.set)
            var gm = g && g.models ? g.models : []
            for (var n = gm.length - 1; n >= 0; n--) {
                var id = "basecamp/" + gm[n].id
                if (!seen[id]) { seen[id] = true; out.unshift(id) }
            }
        }
        root.modelsSeen = out
        settingAt("model")
    }
    property bool gatewayOffered: false
    property bool gatewaySet: false
    property string gatewayNote: ""
    // AI Gateway's app: its core comes with this one, the app does not, and
    // the app is where models are added and this one is allowed (ADR-094).
    // Whether it is installed cannot be known: Basecamp tells no app what
    // else is installed (its intents doc, "oracle"), and refuses an app's
    // calls to its package manager. So both ways are offered: open it, or
    // have Basecamp's App Manager show it to install.
    function openGateway() {
        if (!bridge || typeof bridge.request !== "function") {
            root.gatewayNote = "Open AI Gateway from Basecamp's left bar."
            return
        }
        try {
            bridge.request("basecamp.apps.launch", { app: "ai_gateway" }, function (res) {
                if (!res || !res.ok) root.gatewayNote = "could not open AI Gateway" + (res && res.error ? ": " + res.error : "")
            })
        } catch (e) {
            root.gatewayNote = "this Basecamp cannot open another app: open AI Gateway from its left bar"
        }
    }
    function installGateway() {
        if (!bridge || typeof bridge.request !== "function") {
            root.gatewayNote = "Install AI Gateway from Basecamp's App Manager."
            return
        }
        try {
            bridge.request("apps.install", { name: "ai_gateway" }, function (res) {
                if (res && !res.ok && res.error) root.gatewayNote = "Basecamp did not open AI Gateway to install: " + res.error
            })
            root.gatewayNote = "AI Gateway is shown in Basecamp's App Manager: install it there, add a model source in it, then connect."
        } catch (e) {
            root.gatewayNote = "this Basecamp cannot open its App Manager from here: install AI Gateway from it"
        }
    }
    // Asks AI Gateway for this app's endpoint and hands it to the agent. The
    // first time, AI Gateway asks the person to allow it in its own view.
    function connectGateway() {
        var r = unwrap(callCore("aiGatewayConnect", []))
        if (r && r.set) {
            root.gatewaySet = true
            root.gatewayNote = "AI Gateway connected: " + (r.models ? r.models.length : 0) + " models"
            askModel()
            return
        }
        var code = r ? (r.code || r.error || "") : ""
        if (code === "needs_approval") root.openGateway()
        root.gatewayNote = code === "needs_approval" ? "Allow Shrooms Agents in AI Gateway (its banner, opened for you), then connect again."
                         : code === "denied" ? "AI Gateway was told not to serve Shrooms Agents: change it in AI Gateway, Settings, Apps."
                         : code === "endpoint_off" || code === "starting" ? "AI Gateway's endpoint is starting or off: try again in a moment."
                         : "Not connected: " + (r ? (r.error || r.detail || code) : "no answer from the core")
    }
    function setModelOpenSession(model) {
        if (!agentOpen) return false
        model = String(model || "").trim()
        var path = "/v1/sessions/" + agentOpen.session + "/settings"
        if (agentCall("agentPost", [agentOpen.address, path, JSON.stringify({ model: model })]) === null) return false
        root.said = model ? "session " + agentOpen.session + " now runs on " + model + ", from your next message"
                          : "session " + agentOpen.session + " is back on its machine's default model"
        root.saidBad = false
        return true
    }
    // What the session is for (ADR-063): its skills, a line each as
    // "Name: what it means #tag #tag", and what it may do without asking, a
    // line each. The phone writes the same lines (Agents.kt, rolesText).
    function skillsText(sk) {
        return (sk || []).map(function(x) {
            return x.name + (x.description ? ": " + x.description : "") + (x.tags || []).map(function(t) { return " #" + t }).join("")
        }).join("\n")
    }
    function parseSkills(text) {
        var out = []
        String(text || "").split("\n").forEach(function(line) {
            var tags = []
            line = line.replace(/(^|\s)#([^\s#]+)/g, function(m, pre, t) { tags.push(t.toLowerCase()); return "" }).trim()
            if (!line) return
            var c = line.indexOf(":")
            var name = (c > 0 ? line.slice(0, c) : line).trim(), desc = c > 0 ? line.slice(c + 1).trim() : ""
            if (name) out.push({ name: name, description: desc, tags: tags })
        })
        return out
    }
    function parseDuties(text) {
        return String(text || "").split("\n").map(function(x) { return x.trim() }).filter(function(x) { return x !== "" })
    }
    function askRoles() {
        if (!agentOpen) return
        rolesSkills.text = skillsText(agentInfo ? agentInfo.skills : [])
        rolesDuties.text = (agentInfo && agentInfo.responsibilities ? agentInfo.responsibilities : []).join("\n")
        settingAt("skills")
    }
    function setRolesOpenSession(skillsTxt, dutiesTxt) {
        if (!agentOpen) return false
        var body = { skills: parseSkills(skillsTxt), responsibilities: parseDuties(dutiesTxt) }
        var r = agentCall("agentPost", [agentOpen.address, "/v1/sessions/" + agentOpen.session + "/settings", JSON.stringify(body)])
        if (r === null) return false
        // An agent from before ADR-063 takes the settings and drops what it
        // does not know: nothing comes back (laptop, 2026-10-19).
        if (!rolesKept(body, r)) {
            root.said = agentOpen.name + "'s agent is too old to keep skills: update it, then set them again"
            root.saidBad = true
            return false
        }
        root.said = "what " + agentOpen.session + " is for is on its card now"
        root.saidBad = false
        refreshAgents()
        return true
    }
    function rolesKept(sent, got) {
        return !!got && (!(sent.skills || []).length || (got.skills || []).length > 0)
            && (!(sent.responsibilities || []).length || (got.responsibilities || []).length > 0)
    }
    function rolesNote(d, by) {
        var n = (d.skills || []).length
        return (n ? "good at: " + d.skills.map(function(x) { return x.name }).join(", ") : "no skills set")
               + ((d.responsibilities || []).length ? "; responsible for: " + d.responsibilities.join("; ") : "")
               + (by ? " — set from " + by : "")
    }
    function modelNote(d, by) {
        return (d.model ? "model set to " + d.model : "model back to its machine's default") + (by ? " from " + by : "")
    }
    function renamedTo(to) {
        if (!agentOpen || !to || to === agentOpen.session) return
        var o = agentOpen, from = o.session
        agentCall("agentMoveKept", [o.address, from, to])
        var rd = {}
        for (var k in readTurns) rd[k === readKey(o, from) ? readKey(o, to) : k] = readTurns[k]
        root.readTurns = rd
        savePref("agent_read", JSON.stringify(rd))
        var ap = {}
        for (var a in autoPlay) ap[a === o.address + "/" + from ? o.address + "/" + to : a] = autoPlay[a]
        root.autoPlay = ap
        savePref("agent_autoplay", JSON.stringify(ap))
        openSession(o, to, agentTailNow)
    }
    // The name a session open as session was given, if events say it was
    // renamed; "" if not. An older rename, replayed, names an older name.
    function renamedIn(events, session) {
        var to = ""
        for (var i = 0; i < events.length; i++)
            if (events[i].kind === "renamed" && events[i].data && events[i].data.from === session) to = events[i].data.to || ""
        return to
    }
    // Where the session list is scrolled to; given y, scrolls it there.
    // Where the list was scrolled to, kept across its rebuilds: each refresh
    // hands it new hosts, its rows are made again, and for a moment it is
    // empty and back at the top (it jumped to the top, 2026-10-07).
    // Where the reader is: every move of theirs, the top included, but not
    // what a rebuild does to it. Keeping only positions below the top (as
    // first written) "restored" an old place after the reader had scrolled
    // up to the top: the list jumped down under them (2026-10-16).
    property real hostScrollKept: 0
    property bool hostRebuilding: false
    Connections {
        target: typeof hostList !== "undefined" && hostList.contentItem ? hostList.contentItem : null
        ignoreUnknownSignals: true
        function onContentYChanged() { if (!root.hostRebuilding) root.hostScrollKept = hostList.contentItem.contentY }
    }
    onShownHostsChanged: {
        root.updateHostKeys()
        if (typeof hostList === "undefined" || !hostList.contentItem) return
        root.hostRebuilding = true
        Qt.callLater(function() {
            if (root.hostScrollKept > 0 && hostList.contentItem.contentY === 0) hostList.contentItem.contentY = root.hostScrollKept
            root.hostRebuilding = false
        })
    }
    function hostScroll(y) {
        if (y !== undefined) { hostList.contentItem.contentY = y; root.hostScrollKept = y }
        return hostList.contentItem.contentY
    }
    // For the harness: scrolled as the reader scrolls, nothing else set.
    function hostScrollByHand(y) { hostList.contentItem.contentY = y }
    // A2A tasks from other agents (the phone's AgentChat.taskNote and the
    // session list's lines).
    function taskNote(id, state, summary) { return "task " + id + " " + String(state).replace(/_/g, " ") + (summary ? " — " + summary : "") }
    function tasksLabel(n) { return n > 0 ? (n === 1 ? "1 task" : n + " tasks") : "" }
    function stalledLabel(n) { return "⚠ " + (n === 1 ? "a task stalled" : n + " tasks stalled") + " — no progress after the reminders" }

    // The board: every session a card with its last lines, and a dashed link
    // from an agent to another that is working on a task it asked for. A
    // second layout beside the list (agent_layout), an experiment
    // (2026-10-08); the phone keeps its list.
    property bool boardMode: false
    function setBoard(on) {
        root.boardMode = on
        savePref("agent_layout", on ? "board" : "list")
    }
    // --- goals (ADR-096) ----------------------------------------------------
    // The owner's requests, each with the tasks it led to, wherever they
    // run: kept by the lead session's agent, gathered here from every
    // machine. Waiting on the owner is worked out here, never said by an
    // agent: a question on a task under the goal, a task held for the
    // owner's leave, or a session under it waiting on a permission prompt.
    property bool goalsMode: false
    property var goalsList: []      // [{host, goal}], as the machines last said
    property string goalOpen: ""    // the goal shown whole, by id
    property string goalOpenHost: ""
    function showGoals() {
        root.agentCreating = false
        noteRead()
        root.agentOpen = null
        chatModel.clear()
        root.goalsMode = true
        root.boardMode = false
        root.routinesMode = false
        Qt.callLater(refreshGoals)
    }
    function hideGoals() { root.goalsMode = false; root.goalOpen = "" }
    function refreshGoals() {
        if (!haveCore) return
        var out = [], hs = oneEach(agentHosts)
        for (var i = 0; i < hs.length; i++) {
            var r = unwrap(callCore("agentGet", [hs[i].address, "/v1/goals"]))
            if (!r || !Array.isArray(r.goals)) continue
            for (var j = 0; j < r.goals.length; j++) out.push({ host: hs[i], goal: r.goals[j] })
        }
        root.goalsList = out
    }
    // Open, every few seconds; otherwise slowly, for the count of what waits
    // on the owner beside "goals".
    Timer { interval: root.goalsMode ? 8000 : 45000; repeat: true; running: root.haveCore; onTriggered: root.refreshGoals() }

    // --- routines (ADR-099) -------------------------------------------------
    // A session's own: a schedule, an optional check run without the model,
    // and a prompt it is sent when the check printed something new. Kept by
    // each machine's agent; the overview gathers them all, by when they run.
    property bool routinesMode: false
    property var routinesAll: []      // [{host, session, routine}], soonest first
    property var sessRoutines: []     // the open session's
    property var routineDraft: null   // the routine being written, or null
    function showRoutines() {
        root.agentCreating = false
        noteRead()
        root.agentOpen = null
        chatModel.clear()
        root.goalsMode = false
        root.boardMode = false
        root.routinesMode = true
        Qt.callLater(refreshRoutines)
    }
    function hideRoutines() { root.routinesMode = false }
    function refreshRoutines() {
        if (!haveCore) return
        var out = [], hs = oneEach(agentHosts)
        for (var i = 0; i < hs.length; i++) {
            var r = unwrap(callCore("agentGet", [hs[i].address, "/v1/schedule"]))
            var ss = r && Array.isArray(r.sessions) ? r.sessions : []
            for (var j = 0; j < ss.length; j++)
                for (var k = 0; k < (ss[j].routines || []).length; k++)
                    out.push({ host: hs[i], session: ss[j].session, routine: ss[j].routines[k], paused: ss[j].paused || "" })
        }
        // Soonest first; paused and finished ones last.
        out.sort(function(a, b) {
            var x = routineNextMs(a.routine), y = routineNextMs(b.routine)
            return (x || 8e15) - (y || 8e15)
        })
        root.routinesAll = out
    }
    Timer { interval: 30000; repeat: true; running: root.routinesMode && root.haveCore; onTriggered: root.refreshRoutines() }
    function routineNextMs(r) { return r && r.next && routineOn(r) ? epoch(r.next) : 0 }
    function routineOn(r) { return !(r && r.fields && r.fields.enabled === false) }
    function routinePath() { return "/v1/sessions/" + encodeURIComponent(agentOpen.session) + "/schedule" }
    function loadSessionRoutines() {
        if (!agentOpen) return
        var r = unwrap(callCore("agentGet", [agentOpen.address, routinePath()]))
        root.sessRoutines = r && Array.isArray(r.routines) ? r.routines : []
    }
    // "daily 08:00", "every 2 weeks, Mon 08:00", "once, 24 Dec 18:00".
    function routineWhen(r) {
        var d = new Date(epoch(r.start)), hm = Qt.formatDateTime(d, "HH:mm")
        if (!r.recur) return "once, " + Qt.formatDateTime(d, "d MMM") + " " + hm
        var n = r.recur.interval || 1, f = r.recur.freq
        var unit = { daily: "day", weekly: "week", monthly: "month", yearly: "year" }[f] || f
        var at = f === "weekly" ? Qt.formatDateTime(d, "ddd") + " " + hm
               : f === "monthly" ? "the " + d.getDate() + "., " + hm
               : f === "yearly" ? Qt.formatDateTime(d, "d MMM") + " " + hm : hm
        return (n === 1 ? f : "every " + n + " " + unit + "s,") + " " + at
    }
    function routineNext(r) {
        if (!routineOn(r)) return "paused"
        var t = routineNextMs(r)
        return t ? "next " + Qt.formatDateTime(new Date(t), "ddd d MMM HH:mm") : "not due again"
    }
    function routineLast(r) {
        var rs = r.runs || []
        if (!rs.length) return "not run yet"
        var x = rs[rs.length - 1]
        return Qt.formatDateTime(new Date(epoch(x.ran)), "ddd HH:mm") + ": " + (x.result || "")
    }
    function routinesSummary() {
        var n = sessRoutines.length
        if (!n) return "none"
        var soon = 0
        for (var i = 0; i < n; i++) { var t = routineNextMs(sessRoutines[i]); if (t && (!soon || t < soon)) soon = t }
        return n + (n === 1 ? " routine" : " routines") + (soon ? " · next " + Qt.formatDateTime(new Date(soon), "ddd d MMM HH:mm") : "")
    }
    function pad2(n) { return (n < 10 ? "0" : "") + n }
    function localStamp(d) { return d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate()) + " " + pad2(d.getHours()) + ":" + pad2(d.getMinutes()) }
    function newRoutine() {
        var d = new Date(); d.setDate(d.getDate() + 1); d.setHours(8, 0, 0, 0)
        root.routineDraft = { id: "", title: "", start: localStamp(d), freq: "daily", interval: 1, checks: "", prompt: "", enabled: true }
    }
    function editRoutine(r) {
        var f = r.fields || {}
        root.routineDraft = { id: r.id, title: r.title, start: localStamp(new Date(epoch(r.start))), freq: r.recur ? r.recur.freq : "",
                              interval: r.recur ? (r.recur.interval || 1) : 1, checks: f.checks || "", prompt: f.prompt || "",
                              enabled: f.enabled !== false }
    }
    // The draft written back. Saved here, it is the owner's: a check the
    // session wrote outside a cage runs from now on (ADR-099).
    function saveRoutine(d) {
        if (!agentOpen || !d) return false
        var m = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{1,2}):(\d{2})$/.exec(String(d.start).trim())
        if (!m) { root.said = "when: as 2026-12-22 08:00"; root.saidBad = true; return false }
        var at = new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5])
        var body = { id: d.id || undefined, title: String(d.title).trim(), start: at.toISOString(), freq: d.freq,
                     interval: Math.max(1, parseInt(d.interval) || 1), checks: d.checks, prompt: d.prompt, enabled: d.enabled }
        if (agentCall("agentPost", [agentOpen.address, routinePath(), JSON.stringify(body)]) === null) return false
        root.routineDraft = null
        loadSessionRoutines()
        root.said = "routine " + body.title + " saved"
        root.saidBad = false
        return true
    }
    function setRoutineOn(r, on) {
        editRoutine(r)
        var d = root.routineDraft
        d.enabled = on
        saveRoutine(d)
    }
    // At once, whatever its check prints (ADR-099); its result in the line.
    function runRoutineNow(r) {
        if (!agentOpen) return
        var rec = agentCall("agentPost", [agentOpen.address, routinePath() + "/" + encodeURIComponent(r.id) + "/run", ""])
        if (rec === null) return
        root.said = "routine " + r.title + ": " + (rec.result || "ran")
        root.saidBad = !rec.woke
        loadSessionRoutines()
    }
    function removeRoutine(r) {
        if (!agentOpen) return
        if (agentCall("agentDelete", [agentOpen.address, routinePath() + "/" + encodeURIComponent(r.id)]) === null) return
        loadSessionRoutines()
        root.said = "routine " + r.title + " removed"
        root.saidBad = false
    }
    // From the overview: its session, with its routines open in the settings.
    function openRoutine(item) {
        var ss = item.host.sessions || []
        for (var i = 0; i < ss.length; i++) if (ss[i].name === item.session) {
            hideRoutines()
            openSession(hostFor(item.host, ss[i]), item.session)
            Qt.callLater(function() { root.loadSessionRoutines(); root.routineDraft = null; root.settingAt("routines") })
            return
        }
    }
    // Every task under a goal, on any machine, with where it runs and what it
    // was asked from: those that carry the goal, and those the goal recorded
    // as asked under it (a receiver with an older agent keeps no goal).
    function goalRecorded(id) {
        for (var i = 0; i < goalsList.length; i++)
            if (goalsList[i].goal.id === id) return goalsList[i].goal.tasks || []
        return []
    }
    function goalTasks(id) {
        var rec = {}, rs = goalRecorded(id)
        for (var r = 0; r < rs.length; r++) rec[rs[r].ref] = rs[r].parent || id
        var out = [], hs = oneEach(agentHosts)
        for (var i = 0; i < hs.length; i++) {
            var ts = hs[i].tasks || []
            for (var j = 0; j < ts.length; j++) {
                var md = ts[j].metadata || {}, full = hs[i].name + "/" + ts[j].id
                if (md["shrooms/goal"] === id || rec[full] !== undefined)
                    out.push({ host: hs[i], task: ts[j], parent: md["shrooms/parent"] || rec[full] || id })
            }
        }
        return out
    }
    function taskStateWord(t) {
        var st = String((t.status && t.status.state) || "").replace("TASK_STATE_", "").toLowerCase().replace("_", "-")
        if (t.metadata && t.metadata["shrooms/stalled"]) return "stalled"
        if (t.metadata && t.metadata["shrooms/queued"]) return "queued"
        return st
    }
    // What under a goal waits on the owner, each with the one thing to do.
    function goalWaiting(id) {
        var out = [], ts = goalTasks(id)
        for (var i = 0; i < ts.length; i++) {
            var w = taskStateWord(ts[i].task), md = ts[i].task.metadata || {}
            if (w === "auth-required") out.push({ what: "allow", text: (md["shrooms/from"] || "an agent") + " asks " + (md["shrooms/session"] || "") + " — held for your leave", host: ts[i].host, session: md["shrooms/session"] })
            else if (w === "input-required") out.push({ what: "answer", text: (md["shrooms/session"] || "") + " needs an answer: " + String(md["shrooms/last_worker_line"] || "").slice(0, 160), host: ts[i].host, session: md["shrooms/session"] })
        }
        var hs = oneEach(agentHosts)
        for (var k = 0; k < hs.length; k++) {
            var ss = hs[k].sessions || []
            for (var m = 0; m < ss.length; m++)
                if (ss[m].goal === id && ss[m].state === "waiting")
                    out.push({ what: "approve", text: hs[k].name + "/" + ss[m].name + " waits on a permission prompt", host: hs[k], session: ss[m].name })
        }
        return out
    }
    // The goals in the order they need the owner: waiting first, then
    // proposals and proposed-done, then the rest by age; done ones last.
    function goalRows(list) {
        var order = { "proposed": 1, "proposed-done": 1, "working": 2, "done": 4 }
        var rows = list.map(function(e) {
            var waiting = goalWaiting(e.goal.id)
            return { host: e.host, goal: e.goal, waiting: waiting,
                     rank: e.goal.state !== "done" && waiting.length > 0 ? 0 : (order[e.goal.state] || 3) }
        })
        rows.sort(function(a, b) { return a.rank - b.rank || String(b.goal.updated).localeCompare(String(a.goal.updated)) })
        return rows
    }
    // Archived goals are kept and hidden: shown only when asked for.
    property bool goalsShowArchived: false
    readonly property int goalsArchived: goalsList.filter(function(e) { return e.goal.archived === true }).length
    readonly property var goalRowList: goalRows(goalsList.filter(function(e) { return goalsShowArchived ? e.goal.archived === true : e.goal.archived !== true }))
    // A goal asks something of the owner when an agent proposed it or says it
    // is done, or when something under it waits on them.
    function goalAsks(row) {
        return row.goal.state === "proposed" || row.goal.state === "proposed-done" || (row.goal.state !== "done" && row.waiting.length > 0)
    }
    readonly property int goalsWaiting: goalRowList.reduce(function(n, r) {
        if (r.goal.state === "done") return n
        return n + r.waiting.length + (r.goal.state === "proposed" || r.goal.state === "proposed-done" ? 1 : 0)
    }, 0)
    property bool goalsDoneOpen: false
    // The cards of one section: asks (waiting on the owner), working, done.
    function goalSection(kind) {
        return goalRowList.filter(function(r) {
            if (kind === "asks") return goalAsks(r)
            if (kind === "done") return r.goal.state === "done" && !goalAsks(r)
            return r.goal.state !== "done" && !goalAsks(r)
        })
    }
    // What agents said, without the agent's own state markers ("→ working"),
    // which the card says already; newest first.
    function goalUpdates(g) {
        var bare = ["working", "proposed-done", "proposed done", "done", "in progress"]
        return (g.log || []).filter(function(l) {
            var t = String(l.text).trim()
            return t.indexOf("→ ") !== 0 && bare.indexOf(t.toLowerCase().replace(/\.$/, "")) < 0
        }).slice(-20).reverse()
    }
    function goalLastLine(g) {
        var u = goalUpdates(g)
        return u.length > 0 ? u[0] : null
    }
    function taskDot(word) {
        return word === "completed" ? cAsh : (word === "input-required" || word === "auth-required") ? cAmber
             : word === "failed" || word === "rejected" || word === "stalled" ? cRust : cPhosphor
    }
    // A goal's tasks as a tree, by the task or goal each was asked from:
    // [{depth, host, task}], the goal's own children first.
    function goalTree(id) {
        var ts = goalTasks(id), byParent = {}
        for (var i = 0; i < ts.length; i++) {
            var p = ts[i].parent || id
            if (!byParent[p]) byParent[p] = []
            byParent[p].push(ts[i])
        }
        var out = [], seen = {}
        function walk(parent, depth) {
            var kids = byParent[parent] || []
            for (var k = 0; k < kids.length; k++) {
                var full = kids[k].host.name + "/" + kids[k].task.id
                if (seen[full]) continue
                seen[full] = true
                out.push({ depth: depth, host: kids[k].host, task: kids[k].task })
                walk(full, depth + 1)
            }
        }
        walk(id, 0)
        // Tasks whose parent is not in the tree (an older agent dropped it):
        // shown at the top level, not lost.
        for (var j = 0; j < ts.length; j++) {
            var f = ts[j].host.name + "/" + ts[j].task.id
            if (!seen[f]) { seen[f] = true; out.push({ depth: 0, host: ts[j].host, task: ts[j].task }) }
        }
        return out
    }
    function escapeHtml(t) {
        return String(t || "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
    }
    function goalPath(id) { return "/v1/goals/" + encodeURIComponent(id) }
    function setGoalState(row, state, summary) {
        var r = agentCall("agentPost", [row.host.address, goalPath(row.goal.id) + "/state", JSON.stringify({ state: state, summary: summary || "" })])
        if (r !== null) Qt.callLater(refreshGoals)
    }
    function archiveGoal(row, on) {
        var r = agentCall("agentPost", [row.host.address, goalPath(row.goal.id) + "/archive", JSON.stringify({ archived: on })])
        if (r !== null) Qt.callLater(refreshGoals)
    }
    // Status colours only, as the Shrooms palette means them: amber for what
    // waits on the owner, phosphor for work going, ash for finished.
    function goalTint(row) {
        if (goalAsks(row)) return cAmber
        return row.goal.state === "done" ? cAsh : cPhosphor
    }
    function goalStateWord(state) {
        return state === "proposed" ? "asks to start" : state === "proposed-done" ? "done? confirm" : state
    }
    function openGoalSession(item) {
        if (!item || !item.host || !item.session) return
        var ss = item.host.sessions || []
        // openSession takes the session's name; given the session itself it
        // opened a conversation with no name and another session's lines in
        // it (the owner's first try, 2026-12-17).
        for (var i = 0; i < ss.length; i++) if (ss[i].name === item.session) { openSession(hostFor(item.host, ss[i]), item.session); return }
        openSession(item.host, item.session)
    }
    // The message typed, sent as a goal: its first turn, the title its first
    // line (ADR-096). Straight to the agent, not through the outbox: a goal
    // is made where its lead runs, and said at once if it cannot be.
    function sendAsGoal(text) {
        if (!agentOpen || text.trim() === "") return false
        var r = agentCall("agentPost", [agentOpen.address, "/v1/goals", JSON.stringify({ session: agentOpen.session, text: text.trim() })])
        if (r === null) return false
        root.said = "◆ goal started: " + (r.title || "")
        root.saidBad = false
        root.chatStick = true
        var d = Object.assign({}, drafts); delete d[draftKey(agentOpen)]; root.drafts = d; draftSave.restart()
        return true
    }

    // Esc goes back to the board from a session opened from it — but not
    // while Esc has something nearer to close: a dialog, or the search.
    function escToBoard() {
        if (!boardMode || agentOpen === null || searchOpen) return false
        if (dialogs().some(function(d) { return d.visible })) return false
        showBoard()
        return true
    }
    Shortcut {
        sequence: "Esc"
        context: Qt.WindowShortcut
        enabled: root.boardMode && root.agentOpen !== null && !root.searchOpen
        onActivated: Qt.callLater(root.escToBoard)
    }
    // The board, with no session open in front of it.
    // A tap on a task row: open the session that is WORKING ON it. The task
    // arrived in that session's conversation, which is where a person wants to
    // be - not on the machine that asked.
    // ACK a finished task: the asker has seen the result. It goes to the WORKER's
    // agent (A2A AckTask at /a2a/<session>), because the task lives on the machine
    // that ran it - the board is only the surface that shows it.
        // What an ACK reply MEANS: a JSON-RPC error comes back as a BODY, not as a failure,
        // so this used to say "acked ..." while the agent had refused (no such task, the
        // session renamed away). Pure, so the harness pins it - the call itself starts an
        // async path a test cannot wait on, which is why a direct ackTask() case hangs.
        // Returns the reason to show, or null when the ack really was accepted.
        // Used by every action that writes to the machine side - ack, answer, nudge,
        // cancel. Same shape of reply, same mistake available in each.
        function replyRefusal(reply) {
            if (reply === null || reply === undefined) return "no reply"
            try {
                var o = (typeof reply === "string") ? JSON.parse(reply) : reply
                if (o && o.error) return (o.error.message || "the agent refused")
            } catch (e) { return "unreadable reply" }
            return null
        }

    // Where each action is sent. Pure, so the harness pins them: /v1/, not the A2A route,
    // because the core forwards only /v1/ paths - an agentPost to /a2a/<session> came back
    // an error while the panel said it had worked (2026-10-10).
    function answerPath(id) { return "/v1/tasks/" + String(id || "") + "/answer" }
    function nudgePath(id) { return "/v1/tasks/" + String(id || "") + "/nudge" }
    function cancelPath(id) { return "/v1/tasks/" + String(id || "") + "/cancel" }
    // The body for an answer. Pure, so the harness pins it: a field that sent the wrong
    // key would look like it worked and answer nothing.
    function answerBody(text) { return JSON.stringify({ text: String(text || "") }) }
    function answerIsEmpty(text) { return String(text || "").trim() === "" }

    // Answer in the asker's place. The agent marks it "(answered by DEVICE, in place of
    // the asker)", so this is a person speaking for an agent that is not here.
    function answerTask(row, text) {
        if (!canAnswer(row)) return false
        if (answerIsEmpty(text)) {
            root.said = "nothing to send"; root.saidBad = true; return false
        }
        var refusal = replyRefusal(agentCall("agentPost",
            [row.address, answerPath(row.id), answerBody(text)]))
        if (refusal !== null) {
            root.said = "could not answer " + row.id + (refusal === "no reply" ? "" : ": " + refusal)
            root.saidBad = true
            return false
        }
        // MARKED, not moved: the task is still input-required until the worker's agent
        // says otherwise, and moving it locally would lie about what the fleet knows.
        root.answeredLocal[row.id] = true
        root.said = "answered " + (row.title || row.id)
        root.saidBad = false
        refreshAgents()
        return true
    }

    // Send the asker its note again. Blocked only: the agent answers 409 when the asker is
    // not an agent session, and there is nothing to nudge a person with.
    function nudgeTask(row) {
        if (!canNudge(row)) return false
        var refusal = replyRefusal(agentCall("agentPost", [row.address, nudgePath(row.id), ""]))
        if (refusal !== null) {
            root.said = "could not nudge " + (row.asker || row.id)
                     + (refusal === "no reply" ? "" : ": " + refusal)
            root.saidBad = true
            return false
        }
        root.said = "nudged " + (row.asker || row.id)
        root.saidBad = false
        return true
    }

    // Cancel. The row leaves at once, because the person asked for it to; the fleet follows.
    function cancelTask(row) {
        if (!canCancel(row)) return false
        var refusal = replyRefusal(agentCall("agentPost", [row.address, cancelPath(row.id), ""]))
        if (refusal !== null) {
            root.said = "could not cancel " + row.id + (refusal === "no reply" ? "" : ": " + refusal)
            root.saidBad = true
            return false
        }
        root.cancelledLocal[row.id] = true
        root.said = "cancelled " + (row.title || row.id)
        root.saidBad = false
        refreshAgents()
        return true
    }

    // The rows an "ACK all" would send: the finished-but-unacked ones, and nothing else.
    // Pure, so the harness pins it - a bulk action must not sweep up a task that is still
    // running or one that is already acked.
    // Where an ack is sent. Pure, so the harness pins it: the path is what was wrong -
    // /a2a/<session> is not forwarded by the core, so an ack from Basecamp could never
    // work at all (2026-10-10). The agent serves POST /v1/tasks/{id}/ack.
    function ackPath(id) { return "/v1/tasks/" + String(id || "") + "/ack" }
    function unackedRows(rows) {
        return (rows || []).filter(function(r) {
            return r && r.kind === "task" && r.group === "unacked"
        })
    }
    function ackAllUnacked() {
        // Folded, the panel has no unacked rows to read: the tasks themselves are asked.
        var rows = unackedRows(taskPanelRows(agentHosts, linkFilter, true))
        // Gone from the panel first, then sent: each send waits for its agent, and
        // the list should not sit there while dozens of them go out.
        markAcked(rows.map(function(r) { return r.id }), true)
        Qt.callLater(function() {
            var failed = 0
            for (var i = 0; i < rows.length; i++) if (!ackTask(rows[i], true)) failed++
            root.said = failed ? "could not ack " + failed + " of " + rows.length : "acked " + rows.length + " tasks"
            root.saidBad = failed > 0
            refreshAgents()
        })
        return rows.length
    }
    function ackTask(row, quiet) {
        if (!row || row.kind !== "task") return false
        // /v1/, not the A2A route: the core forwards only /v1/ paths, so an agentPost to
        // /a2a/<session> came back an error and the panel said "could not ack" - the ack
        // could never work from Basecamp at all (2026-10-10). The agent grew
        // POST /v1/tasks/{id}/ack for this.
        markAcked([row.id], true)
        var refusal = replyRefusal(agentCall("agentPost", [row.address, ackPath(row.id), ""]))
        if (refusal !== null) {
            markAcked([row.id], false)
            root.said = "could not ack " + row.id + (refusal === "no reply" ? "" : ": " + refusal)
            root.saidBad = true
            return false
        }
        root.said = "acked " + (row.title || row.id)
        root.saidBad = false
        if (!quiet) refreshAgents()
        return true
    }
    function openTaskRow(row) {
        if (!row || row.kind !== "task") return
        // By name, among the machines as shown: a machine on two meshes is
        // there once, as it last answered (meshHosts).
        var hs = meshHosts
        for (var i = 0; i < hs.length; i++) {
            if (hs[i].name !== row.machine) continue
            // Arm the jump BEFORE the session loads: rebuildChat matches on the id as
            // soon as the events arrive, and falls back to the search if they never do.
            root.jumpRef = String(row.id || "")
            root.jumpToId = taskMessageId(row.id)
            // NO tail/fresh arguments: passing `true` for tail made the watch "-1" (fresh
            // negates it), which is ONE event - the session opened with a single line and
            // "N earlier events not loaded" (2026-10-10). The default tail is what opens a
            // session the way the list does.
            openSession(hostFor(hs[i], (hs[i].sessions || []).filter(function(x) { return x.name === row.session })[0]), row.session)
            return
        }
    }
    function showBoard() {
        root.agentCreating = false
        noteRead()
        root.agentOpen = null
        chatModel.clear()
        root.routinesMode = false
        setBoard(true)
    }
    function boardKey(h, name) { return h.name + "/" + name }
    // The cards: the starred first, as in the list, then each machine's.
    function boardCards(hosts) {
        var out = [], starred = []
        for (var i = 0; i < hosts.length; i++) {
            var ss = hosts[i].sessions || []
            for (var j = 0; j < ss.length; j++) {
                var c = { key: boardKey(hosts[i], ss[j].name), host: hostFor(hosts[i], ss[j]), sess: ss[j] }
                if (ss[j].starred) starred.push(c); else out.push(c)
            }
        }
        starred.sort(function(a, b) { return a.sess.name === b.sess.name ? (a.host.name < b.host.name ? -1 : 1) : (a.sess.name < b.sess.name ? -1 : 1) })
        return starred.concat(out)
    }
    // Who asked: a task's shrooms/from is "DEVICE (MACHINE/SESSION)" — the
    // device the mesh names and the session it claims to be. The card is the
    // claimed session's on that machine; a machine named a little otherwise
    // ("laptop" for "laptop.home") still finds it; an asker that is no
    // session (the CLI, an app) has no card.
    function askerKey(from, keys) {
        // The same two shapes askerName knows about. A CAGED sender is
        // "laptop (laptop/shrooms, in a cage)": the old regex captured "shrooms, in a cage"
        // as the session, found no such card, and the link silently vanished.
        var m = /\(([^)\/]+)\/([^),]+)(,\s*[^)]*)?\)\s*$/.exec(String(from || ""))
        if (!m) return ""
        var want = m[1] + "/" + m[2]
        if (keys[want]) return want
        for (var k in keys) {
            var slash = k.indexOf("/")
            var mach = k.substring(0, slash), sess = k.substring(slash + 1)
            if (sess === m[2] && (mach.indexOf(m[1] + ".") === 0 || m[1].indexOf(mach + ".") === 0)) return k
        }
        return ""
    }
    // The links: one per open task whose asker and worker both have a card,
    // from the asker to the worker.
    function boardEdges(hosts) {
        var keys = {}, out = []
        for (var i = 0; i < hosts.length; i++) {
            var ss = hosts[i].sessions || []
            for (var j = 0; j < ss.length; j++) keys[boardKey(hosts[i], ss[j].name)] = true
        }
        for (i = 0; i < hosts.length; i++) {
            var ts = hosts[i].tasks || []
            for (j = 0; j < ts.length; j++) {
                var t = ts[j], md = t.metadata || {}, st = t.status ? t.status.state : ""
                if (/COMPLETED|FAILED|CANCELED|REJECTED/.test(st)) continue
                var to = boardKey(hosts[i], md["shrooms/session"] || "")
                var from = askerKey(md["shrooms/from"], keys)
                if (!keys[to] || from === "" || from === to) continue
                out.push({ id: t.id, from: from, to: to, state: md["shrooms/stalled"] ? "stalled" : stateWordOf(st) })
            }
        }
        return out
    }
    function stateWordOf(st) { return String(st || "").replace(/^TASK_STATE_/, "").toLowerCase().replace(/_/g, "-") }
    // The links, ONE ENTRY PER PAIR of sessions, carrying the tasks on it: how
    // many are open and the tone of the most urgent. A task that needs a person
    // is what someone must see from across the board, so it wins the link's
    // colour; a stalled one is next; otherwise the link is working.
    function boardLinkList(hosts) {
        var keys = {}, out = [], byPair = {}
        for (var i = 0; i < hosts.length; i++) {
            var ss = hosts[i].sessions || []
            for (var j = 0; j < ss.length; j++) keys[boardKey(hosts[i], ss[j].name)] = true
        }
        for (i = 0; i < hosts.length; i++) {
            var ts = hosts[i].tasks || []
            for (j = 0; j < ts.length; j++) {
                var t = ts[j], md = t.metadata || {}, w = stateWordOf(t.status ? t.status.state : "")
                if (/completed|failed|canceled|rejected|expired/.test(w)) continue
                var to = boardKey(hosts[i], md["shrooms/session"] || "")
                var from = askerKey(md["shrooms/from"], keys)
                if (!keys[to] || from === "" || from === to) continue
                // Both directions are ONE link, so their tasks share a badge.
                var pair = pairKeyOf(from, to)
                if (pair === "") continue
                if (!byPair[pair]) {
                    byPair[pair] = { from: from, to: to, count: 0, needsYou: 0, blocked: 0,
                                     stalled: 0, working: 0, tasks: [], tone: "working" }
                    out.push(byPair[pair])
                }
                var e = byPair[pair]
                e.count++
                e.tasks.push({ id: t.id, title: taskTitleOf(t), state: taskStalledOf(t) ? "stalled" : w })
                // The GROUP, not the raw state: input-required now covers both Needs you and
                // Blocked, and only the first is "a person is waiting". Counting the state
                // made a link whose tasks are all Blocked say "needs you" - the very thing
                // this change exists to stop (the reviewer, live pass).
                var lg = taskGroup(t)
                if (lg === "needs-you") e.needsYou++
                else if (lg === "blocked") e.blocked++
                else if (taskStalledOf(t)) e.stalled++
                else e.working++
                e.tone = e.needsYou > 0 ? "input-required"
                       : e.blocked > 0 ? "blocked" : e.stalled > 0 ? "stalled" : "working"
            }
        }
        return out
    }
    readonly property var boardLinkData: boardLinkList(meshHosts)
    // What a session OWES and what it is WAITING FOR: the tasks it is working on,
    // and the tasks it asked others for. A card doing four things should say so.
    function cardLoad(hosts) {
        var keys = {}, out = {}
        for (var i = 0; i < hosts.length; i++) {
            var ss = hosts[i].sessions || []
            for (var j = 0; j < ss.length; j++) keys[boardKey(hosts[i], ss[j].name)] = true
        }
        for (i = 0; i < hosts.length; i++) {
            var ts = hosts[i].tasks || []
            for (j = 0; j < ts.length; j++) {
                var t = ts[j], md = t.metadata || {}, w = stateWordOf(t.status ? t.status.state : "")
                if (/completed|failed|canceled|rejected|expired/.test(w)) continue
                var mine = boardKey(hosts[i], md["shrooms/session"] || "")
                if (keys[mine]) { out[mine] = out[mine] || { waiting: 0, asked: 0 }; out[mine].waiting++ }
                var from = askerKey(md["shrooms/from"], keys)
                if (from !== "" && keys[from]) { out[from] = out[from] || { waiting: 0, asked: 0 }; out[from].asked++ }
            }
        }
        return out
    }
    readonly property var cardLoadData: cardLoad(meshHosts)
    // A short label for a load count: "2 owed · 1 asked", and nothing when idle.
    function loadLabel(l) {
        if (!l) return ""
        var bits = []
        if (l.waiting > 0) bits.push(l.waiting + " owed")
        if (l.asked > 0) bits.push(l.asked + " asked")
        return bits.join(" \u00b7 ")
    }
    // A link's badge: the count, and the word when it is not simply working.
    function linkLabel(e) {
        if (!e || e.count < 1) return ""
        if (e.needsYou > 0) return e.count + (e.needsYou === 1 ? " \u00b7 needs you" : " \u00b7 " + e.needsYou + " need you")
        if (e.blocked > 0) return e.count + (e.blocked === 1 ? " \u00b7 blocked" : " \u00b7 " + e.blocked + " blocked")
        if (e.stalled > 0) return e.count + " \u00b7 stalled"
        return String(e.count)
    }

    // ---- the tasks themselves, read live from the agents -------------------
    // A link on the board IS a task, and so is a row in the tasks panel: the
    // same objects, read from the machine that ran them. Nothing is copied to a
    // hub, so there is no bridge lag and no second copy to disagree with.
    //
    // A task's NAME: the asker's title (shrooms/title), else the first line of
    // the request (the A2A history's ROLE_USER message), else the worker's
    // summary. Same precedence the hub board uses, so the two never disagree.
    function taskTitleOf(t) {
        var md = (t && t.metadata) || {}
        var named = oneLine(md["shrooms/title"] || (t && t.title))
        if (named !== "") return named
        var h = (t && t.history) || []
        for (var i = 0; i < h.length; i++) {
            var m = h[i]
            if (!m) continue
            var role = String(m.role || "").toLowerCase()
            if (role !== "" && role !== "role_user" && role !== "user") continue
            var p = (m.parts && m.parts[0] && m.parts[0].text) || m.text || m.content || ""
            var line = oneLine(firstLine(p))
            if (line !== "") return line
        }
        return oneLine(t && t.summary)
    }
    // One line, whitespace collapsed. NOT cut: fitting a narrow card is the view's job
    // (elide: Text.ElideRight), and a second number in the data would only drift from the
    // store's 120. A wide panel can then show more of the same title.
    function oneLine(s) {
        return String(s === null || s === undefined ? "" : s).replace(/\s+/g, " ").trim()
    }
    // The first line only: a request is usually "From X..." and then the ask.
    function firstLine(s) {
        if (s === null || s === undefined) return ""
        var parts = String(s).split("\n")
        for (var i = 0; i < parts.length; i++) { var l = parts[i].trim(); if (l !== "") return l }
        return ""
    }
    // What the task last said, for the line under the title.
    function taskLatestOf(t) {
        try { return oneLine(t.status.message.parts[0].text) } catch (e) { return "" }
    }
    function taskAtOf(t) { return (t && t.status && t.status.timestamp) || "" }
    function taskAckedOf(t) { return !!((t && t.metadata) || {})["shrooms/acknowledged"] }
    function taskStalledOf(t) { return !!((t && t.metadata) || {})["shrooms/stalled"] }
    // Which group a row belongs to. "Needs you" first: a task waiting on a
    // person is the only one that is urgent. Acked tasks are finished and are
    // not listed at all - the list is what is still owed.
    function taskGroup(t) {
        var w = stateWordOf(t && t.status ? t.status.state : "")
        // input-required SPLITS, and this is the whole point of the change: the state says
        // the worker is waiting, not that it waits on YOU. If the asker claims a session,
        // the worker is waiting on another AGENT ("Blocked"); if the asker is only a
        // device, a person asked and is waiting ("Needs you", the one urgent group).
        // Stalled does not outrank either: a task waiting on an answer is still waiting.
        // input-required SPLITS: the state says the worker is waiting, not that it waits on
        // YOU. A session claim means another AGENT is being waited on ("Blocked"); a device
        // only means a PERSON asked and is waiting ("Needs you", the one urgent group).
        // Stalled does not outrank either: a task waiting on an answer is still waiting.
        if (w === "input-required") {
            return askerHasSession(((t && t.metadata) || {})["shrooms/from"]) ? "blocked" : "needs-you"
        }
        if (taskStalledOf(t)) return "stalled"
        if (/completed|failed|canceled|rejected|expired/.test(w)) return taskAckedOf(t) ? "done" : "unacked"
        return "working"
    }
    readonly property var taskGroupOrder: ["needs-you", "blocked", "working", "stalled", "unacked"]
    // Where a link badge is drawn vertically, clamped into the canvas. The top row's links
    // arc ABOVE the cards, so an unclamped badge lands under the header and is cut in half -
    // and a badge half off the top reads as a rendering fault, which is worse than not
    // drawing it. Pure, so the harness pins it and a mutation fails.
    function badgeY(y, height, pad) {
        var p = (pad === undefined) ? 9 : pad
        return Math.max(p, Math.min(y, height - p))
    }
    function taskGroupLabel(g) {
        return g === "needs-you" ? "Needs you" : g === "blocked" ? "Blocked"
             : g === "working" ? "Working" : g === "stalled" ? "Stalled" : "Done, unacked"
    }
    // The header count is for Needs you only: it is the group where a number means "this
    // many people are waiting on you". Blocked is ash and uncounted - it is a fact about
    // the fleet, not a thing the reader owes.
    // Every group header keeps its count (the reviewer, live pass): the count is a
    // fact about the fleet. What stays Needs-you-only is the AMBER, and the board
    // link's count - those are the "a person is waiting" signal.
    function groupShowsCount(g) { return true }
    // A header reads "Needs you  3" where a count means something, and just "Blocked"
    // where it does not. Pure, so the harness pins it.
    function headerText(row) {
        if (!row || row.kind !== "header") return ""
        return row.count > 0 ? row.label + "  " + row.count : row.label
    }
    // A two-step cancel: the link asks once, then sends. Pure, so the harness pins
    // that the first tap can never be the one that cancels.
    function cancelLabel(armed) { return armed ? "sure?" : "cancel" }

    // Does the asker claim a SESSION? Three shapes reach us:
    //   "laptop.default (laptop/SPEL)"          -> yes, an agent asked
    //   "laptop (laptop/shrooms, in a cage)"    -> yes, a caged agent asked
    //   "nothing.default" / "pi5.office"        -> no: a device only, so a PERSON asked
    // This is the split between "Needs you" and "Blocked", so it is pure and pinned.
    function askerHasSession(from) {
        return /\(([^)\/]+)\/([^),]+)(,\s*[^)]*)?\)\s*$/.test(String(from || ""))
    }

    // A row's second line. Blocked names whom it waits on - the reader needs to know it is
    // not them; everything else says who asked whom, as before.
    function rowSecondLine(row, now) {
        if (!row) return ""
        if (row.group === "blocked") {
            return "waiting on " + (row.asker || "?") + " \u00b7 " + ageLabel(row, now)
        }
        return (row.asker || "?") + " \u2192 " + (row.worker || "?")
             + "  " + ageLabel(row, now)
    }

    // The question, on BOTH groups that are waiting for an answer. The status message is
    // the question when a task is input-required, and a person should not have to open the
    // session to read it.
    function rowQuestion(row) {
        if (!row || (row.group !== "needs-you" && row.group !== "blocked")) return ""
        return row.latest ? "needs: " + row.latest : ""
    }

    // Which actions a row offers. Pure, so the harness pins the gating: nudge only makes
    // sense where the asker is an agent (the agent answers 409 otherwise), and answering
    // or cancelling a task that is still running would fight the worker.
    function canAnswer(row) { return !!row && (row.group === "needs-you" || row.group === "blocked") }
    function canNudge(row) { return !!row && row.group === "blocked" }
    function canCancel(row) { return !!row && (row.group === "needs-you" || row.group === "blocked") }

    // A row is as tall as it has content. A header is one line. A waiting row carries its
    // title, its second line, the question (up to three lines) and its actions; anything
    // else carries what it always did. Pure, so the harness pins it - a fixed height left
    // either a gap or a clipped question.
    function rowHeightFor(row) {
        if (!row || row.kind === "header") return root.sz(26)
        if (row.group === "needs-you" || row.group === "blocked") return root.sz(104)
        return row.latest ? root.sz(58) : root.sz(42)
    }
    // The age, in the units a person reads.
    function ageOf(at, now) {
        var ms = Date.parse(at)
        if (isNaN(ms)) return ""
        var s = Math.max(0, Math.floor(((now === undefined ? Date.now() : now) - ms) / 1000))
        if (s < 60) return s + "s"
        if (s < 3600) return Math.floor(s / 60) + "m"
        if (s < 86400) return Math.floor(s / 3600) + "h"
        return Math.floor(s / 86400) + "d"
    }
    // The age, labelled for what it is: "quiet 2h" while a task is open (how long since it
    // last moved), "done 3h" once it is finished (how long since it finished).
    // The clock is an ARGUMENT, so a row's age is a binding on nowMs and the row itself
    // does not change with it. Pure, so the harness pins both halves: the row has no
    // clock-derived field, and the label moves when the clock does.
    function ageLabel(row, now) {
        if (!row || !row.at) return ""
        var a = ageOf(row.at, now)
        return a === "" ? "" : (row.quiet ? "quiet " : "done ") + a
    }

    // Does this card have a task waiting on a person? That is what amber is for.
    // The rows are a parameter so it can be pinned against a fixture: reading
    // root.taskPanelList directly is untestable, because that reads the live hosts.
    function cardNeedsYou(key, rows) {
        rows = rows || root.taskPanelList
        for (var i = 0; i < rows.length; i++) {
            if (rows[i].kind === "task" && rows[i].group === "needs-you"
                && (rows[i].machine + "/" + rows[i].session) === key) return true
        }
        return false
    }

    // The asker as a SESSION, not the device claim. Two shapes to know about:
    //   "laptop.default (laptop/SPEL)"                 -> SPEL
    //   "laptop (laptop/shrooms, in a cage)"           -> shrooms, and it IS caged
    //   "pi5.office"                                   -> no session at all: a phone or
    //                                                     Basecamp user. Someone asked, so
    //                                                     show the DEVICE rather than nobody.
    // The cage used to come through as part of the session ("shrooms, in a cage"), which then
    // matched no card and silently dropped the link.
    function askerName(from) {
        var s = String(from || "")
        var m = /\(([^)\/]+)\/([^),]+)(,\s*[^)]*)?\)\s*$/.exec(s)
        if (m) return m[2].trim()
        return s.trim()
    }
    function askerCaged(from) {
        return /,\s*in a cage/.test(String(from || ""))
    }
    // Every task on every machine, as the panel's rows. The machines' own
    // answers, straight through, grouped in the order a person needs them.
    // NO clock argument: a row that depends on nowMs is rebuilt on every tick, the
    // Repeater recreates every delegate, and the panel shifts under the cursor - a
    // click then acked the row that had slid into place, not the one aimed at
    // (2026-10-10). The row carries `at`; the AGE is a binding on nowMs in the view.
    function taskRows(hosts) {
        var out = []
        // Every session key, so a row can name the asker the same way a link does
        // (askerKey) - a link's pair is "asker>worker" and the panel filters on it.
        var keys = {}
        for (var k = 0; k < (hosts || []).length; k++) {
            var ks = hosts[k].sessions || []
            for (var q = 0; q < ks.length; q++) keys[boardKey(hosts[k], ks[q].name)] = true
        }
        for (var i = 0; i < (hosts || []).length; i++) {
            var h = hosts[i], ts = h.tasks || []
            for (var j = 0; j < ts.length; j++) {
                var t = ts[j], g = taskGroup(t)
                if (g === "done") continue
                // Acked here and not yet reported so by its agent: gone at once.
                if (root.ackedHere[t.id]) continue
                // Cancelled here a moment ago: the row leaves at once rather than waiting
                // for the fleet to come back with the new state.
                if (root.cancelledLocal && root.cancelledLocal[t.id]) continue
                var md = t.metadata || {}, who = md["shrooms/session"] || ""
                var from = md["shrooms/from"] || ""
                // A row is never a gap: a task from an older agent may have no title, no
                // request and no summary, and the id is still something a person can use.
                var title = taskTitleOf(t)
                if (title === "") title = String(t.id || "(no id)")
                out.push({ id: t.id, group: g, title: title, latest: taskLatestOf(t),
                           from: from, asker: askerName(from), caged: askerCaged(from),
                           worker: who, machine: h.name, address: h.address, session: who,
                           askerKey: askerKey(from, keys),
                           at: taskAtOf(t),
                           // `status.timestamp` is the last UPDATE, so this is how long the
                           // task has been QUIET, not how long since it was asked. Say which:
                           // a task asked three days ago that moved a minute ago is quiet 1m.
                           quiet: g !== "unacked",
                           acked: taskAckedOf(t), stalled: taskStalledOf(t),
                           answered: !!root.answeredLocal[t.id] })
            }
        }
        out.sort(function(a, b) {
            var d = root.taskGroupOrder.indexOf(a.group) - root.taskGroupOrder.indexOf(b.group)
            return d !== 0 ? d : (a.at < b.at ? -1 : a.at > b.at ? 1 : 0)
        })
        return out
    }
    readonly property var taskRowList: taskRows(meshHosts)
    // The panel's rows INCLUDING a header before each group that has something in
    // it. One flat list, because a QML Repeater cannot insert a header when a
    // value changes - and a group with nothing in it gets no header, so the
    // panel never shows an empty heading.
    // Which link's badge is at this point, as its pair, or "" for none. Pure, so the
    // harness pins it: a harness cannot click through layers, and that is exactly the
    // behaviour that broke - a press off every badge must be handed to the card below.
    function badgeAt(hits, x, y) {
        for (var i = 0; i < (hits || []).length; i++) {
            var b = hits[i]
            if (x >= b.x && x <= b.x + b.w && y >= b.y && y <= b.y + b.h) return b.pair
        }
        return ""
    }
    // A pair written the way a row writes it - the session names, not the raw keys:
    // "laptop/a>pi5/b" reads "a -> b". Pure.
    function pairLabel(pair) {
        var s = String(pair || "")
        var i = s.indexOf(">")
        if (i < 0) return s
        var a = s.slice(0, i), b = s.slice(i + 1)
        var j = a.lastIndexOf("/"), k = b.lastIndexOf("/")
        // Both ways round, because the filter shows the link in both directions.
        return (j >= 0 ? a.slice(j + 1) : a) + " \u2194 " + (k >= 0 ? b.slice(k + 1) : b)
    }
    // A link is between TWO cards, and a task may run either way along it. One arc, one
    // badge, one filter: the key SORTS the two, so a->b and b->a are the same link. Two
    // directions used to make two badges at the same midpoint, and a tap returned the
    // first - the hidden one - so the live pass filtered to the opposite direction and
    // the panel came out empty (2026-10-10). Pure, so the harness pins it.
    function pairKeyOf(a, b) {
        a = String(a || "")
        b = String(b || "")
        if (a === "" || b === "") return ""
        return a < b ? a + ">" + b : b + ">" + a
    }
    // The link a row belongs to, written the way a link is: "asker>worker". Pure.
    // A group HEADER is not a row: it has no machine/session, and "undefined/undefined"
    // would be a pair no task has. A plain task row is accepted with or without the
    // `kind` that taskPanelRows adds - requiring it made this answer "" for a row from
    // taskRows, which is the same empty panel by another route (2026-10-10).
    function panelPair(row) {
        if (!row || row.kind === "header") return ""
        if (!row.machine || !row.session) return ""
        return pairKeyOf(row.askerKey, row.machine + "/" + row.session)
    }
    // Tapping a link filters the panel to that pair rather than opening a second list.
    // An empty pair is every task, which is what "x all tasks" clears back to.
    function linkFiltered(rows, pair) {
        if (!pair) return rows
        return rows.filter(function(r) { return panelPair(r) === pair })
    }
    // showDone false folds "Done, unacked" into its header: the list is what needs a
    // person and what is under way, not a pile of finished work (2026-10-10). Left out,
    // everything is shown.
    function taskPanelRows(hosts, pair, showDone) {
        var rows = linkFiltered(taskRows(hosts), pair), out = [], last = null
        for (var i = 0; i < rows.length; i++) {
            if (rows[i].group !== last) {
                last = rows[i].group
                out.push({ kind: "header", group: last, label: taskGroupLabel(last),
                           count: groupShowsCount(last)
                                  ? rows.filter(function(r) { return r.group === last }).length : 0 })
            }
            if (showDone === false && rows[i].group === "unacked") continue
            out.push(Object.assign({ kind: "task" }, rows[i]))
        }
        return out
    }
    property bool showDone: false
    // Tasks acked from here, by id, until their agents report them so: an ACK takes
    // the row away at once instead of after the next round of every agent.
    property var ackedHere: ({})
    function markAcked(ids, on) {
        var next = Object.assign({}, root.ackedHere)
        for (var i = 0; i < ids.length; i++) { if (on) next[ids[i]] = true; else delete next[ids[i]] }
        root.ackedHere = next
    }
    // The pair a link tap filtered to, or  for all of them.
    property string linkFilter: ""
    // Where the link badges were drawn, so a tap on one can filter the panel to its
    // pair. Written by the canvas, read by the tap handler.
    property var badgeHit: []
    readonly property var taskPanelList: taskPanelRows(meshHosts, linkFilter, showDone)

    function edgeTint(state) {
        return state === "working" ? cPhosphor : state === "input-required" ? cAmber : state === "stalled" ? cRust : cAsh
    }
    // A link's curve between two cards (x, y, w, h), as a cubic Bézier's four
    // points: cards in a row, from top to top, arcing over the row by lift
    // (and further for cards further apart, so it clears those between);
    // otherwise from the facing edges, bottom to top. spread parts several
    // links between the same two cards.
    function linkCurve(a, b, spread, lift) {
        var ax = a.x + a.w / 2, bx = b.x + b.w / 2
        if (Math.abs(a.y - b.y) < a.h / 2) {
            var y0 = a.y, y1 = b.y
            // Not off the top of the board: a curve's peak is 3/4 of its lift.
            var up = Math.min(lift + Math.abs(bx - ax) * 0.12 + spread, 2.5 * lift, (Math.min(y0, y1) - 2) / 0.75)
            var sx = ax + (bx > ax ? 1 : -1) * a.w * 0.2, ex = bx - (bx > ax ? 1 : -1) * b.w * 0.2
            return [{ x: sx, y: y0 }, { x: sx, y: y0 - up }, { x: ex, y: y1 - up }, { x: ex, y: y1 }]
        }
        var down = b.y > a.y
        // Leaving and arriving off-centre, towards each other: a link that
        // goes on sideways does not start where one from above arrives.
        var side = Math.abs(bx - ax) < a.w / 4 ? 0 : (bx > ax ? 1 : -1)
        var s = { x: ax + side * a.w * 0.2 + spread, y: down ? a.y + a.h : a.y }, e = { x: bx - side * b.w * 0.2 + spread, y: down ? b.y : b.y + b.h }
        var dy = (e.y - s.y) / 2
        return [s, { x: s.x, y: s.y + dy }, { x: e.x, y: e.y - dy }, e]
    }
    function bezierAt(p, t) {
        var u = 1 - t
        return { x: u*u*u*p[0].x + 3*u*u*t*p[1].x + 3*u*t*t*p[2].x + t*t*t*p[3].x,
                 y: u*u*u*p[0].y + 3*u*u*t*p[1].y + 3*u*t*t*p[2].y + t*t*t*p[3].y }
    }
    // Dashes drawn by hand along the curve (no reliance on setLineDash), an
    // arrowhead at the worker's end and a dot at the asker's.
    function drawDashed(ctx, p, color, offset, width) {
        var dash = 6, gap = 5, period = dash + gap
        ctx.strokeStyle = color; ctx.fillStyle = color; ctx.lineWidth = width; ctx.lineCap = "round"
        // Steps of about 2 px, so every dash is as long as the next.
        var hull = 0
        for (var k = 1; k < 4; k++) hull += Math.sqrt((p[k].x - p[k-1].x) * (p[k].x - p[k-1].x) + (p[k].y - p[k-1].y) * (p[k].y - p[k-1].y))
        var steps = Math.max(40, Math.ceil(hull / 2)), prev = p[0], along = (period - offset % period) % period
        ctx.beginPath()
        for (var i = 1; i <= steps; i++) {
            var q = bezierAt(p, i / steps)
            var len = Math.sqrt((q.x - prev.x) * (q.x - prev.x) + (q.y - prev.y) * (q.y - prev.y))
            var mid = along + len / 2
            if (mid % period < dash) { ctx.moveTo(prev.x, prev.y); ctx.lineTo(q.x, q.y) }
            along += len
            prev = q
        }
        ctx.stroke()
        var tip = p[3], back = bezierAt(p, 0.95)
        var ang = Math.atan2(tip.y - back.y, tip.x - back.x), h = width * 5
        ctx.beginPath()
        ctx.moveTo(tip.x, tip.y)
        ctx.lineTo(tip.x - h * Math.cos(ang - 0.45), tip.y - h * Math.sin(ang - 0.45))
        ctx.lineTo(tip.x - h * Math.cos(ang + 0.45), tip.y - h * Math.sin(ang + 0.45))
        ctx.closePath(); ctx.fill()
        ctx.beginPath(); ctx.arc(p[0].x, p[0].y, width * 1.6, 0, 2 * Math.PI); ctx.fill()
    }
    readonly property var boardCardList: boardCards(meshHosts)
    readonly property var boardEdgeList: boardEdges(meshHosts)
    function askDelete() { deleteDialog.open() }
    // The settings, open with one row's editor showing ("" for none).
    function settingAt(r) { settingsDialog.row = r; if (!settingsDialog.visible) settingsDialog.open() }
    function dialogs() { return [usageDialog, voiceDialog, deleteDialog, restartDialog, readingDialog, settingsDialog, filesDialog, cagedDialog] }
    function closeDialogs() { dialogs().forEach(function(d) { d.close() }) }
    function deleteDialogOpen() { return deleteDialog.visible }
    function deleteOpenSession() {
        if (!agentOpen) return false
        var r = agentCall("agentDelete", [agentOpen.address, "/v1/sessions/" + agentOpen.session])
        if (r === null) return false
        root.said = "deleted session " + agentOpen.session
        root.saidBad = false
        root.agentOpen = null
        chatModel.clear()
        refreshAgents()
        return true
    }

    // Usage (the agents' GET /v1/usage, the phone's UsageView): per turn, the
    // device that asked — its mesh address, which WireGuard makes unforgeable —
    // the machine whose model answered, the model, tokens, cost and time; every
    // machine asked, summed by who, where and which model.
    property var usageRows: null         // null while asking
    property var usageMissing: []
    property int usageDays: 7
    property string usageMeasure: "output"   // output, turns, cost, busy
    function usageSince(days, today) {
        if (days <= 0) return ""
        var d = today ? new Date(today) : new Date()
        d.setDate(d.getDate() - (days - 1))
        return Qt.formatDate(d, "yyyy-MM-dd")
    }
    function openUsage() {
        usageDialog.open()
        loadUsage()
    }
    // Every machine asked at once, in the background (agentGather), and the
    // answers shown as they come: asked one after another from here, each
    // call held the window, and a machine away held it the longest.
    property var usageHosts: []
    // Where each Claude subscription stands (the agent's "limits", Claude
    // Code's own reports): the phone's UsageView.parseLimits and accounts.
    property var usagePlans: []
    // Pay-as-you-go keys (Venice), once each: what is left and when it refills.
    property var usageCredits: []
    // Each machine's newest reading, from its session list (refreshAgents).
    property var liveLimits: ({})
    // The session quota at a glance — the phone's UsageView.glance: the
    // 5-hour window's share on the busiest account, and a level: 0 fine, 1
    // from half of it (slow down), 2 from 80% or once a request was refused.
    function planGlance(plans) {
        var top = null
        for (var i = 0; i < plans.length; i++) {
            var p = plans[i], w = p.windows.filter(function(x) { return x.name === "five_hour" })[0]
            if (!w) w = p.windows.slice().sort(function(a, b) { return b.utilization - a.utilization })[0]
            var share = w ? w.utilization : 0, refused = p.status === "rejected"
            var rank = refused ? 2 : share
            if (!top || rank > top.rank) top = { rank: rank, share: share, refused: refused }
        }
        if (!top) return null
        return { percent: Math.floor(top.share * 100), level: top.refused || top.share >= 0.8 ? 2 : top.share >= 0.5 ? 1 : 0 }
    }
    function planLevel(u) { return u >= 0.8 ? 2 : u >= 0.5 ? 1 : 0 }
    readonly property var usageGlance: planGlance(planAccounts(Object.keys(liveLimits).map(function(k) { return liveLimits[k] })))
    // The phone's UsageView.parseCredits / keys / creditLine.
    function usageCreditsOf(machine, cs) {
        if (!Array.isArray(cs)) return []
        return cs.map(function(c) {
            return { machines: [machine], provider: c.provider || "", key: c.key || "", balances: c.balances || {},
                     resetsAt: Date.parse(c.resets_at) || 0, at: Date.parse(c.at) || 0, error: c.error || "",
                     runsOutAt: Date.parse(c.runs_out_at) || 0, leftAtRefill: c.left_at_refill === undefined ? -1 : Number(c.left_at_refill) }
        })
    }
    function creditKeys(all) {
        var groups = {}, keys = []
        for (var i = 0; i < all.length; i++) {
            var k = all[i].provider + "/" + all[i].key
            if (!(k in groups)) { groups[k] = []; keys.push(k) }
            groups[k].push(all[i])
        }
        keys.sort()
        return keys.map(function(k) {
            var cs = groups[k], newest = cs[0], ms = []
            for (var j = 0; j < cs.length; j++) {
                if (cs[j].at > newest.at) newest = cs[j]
                for (var m = 0; m < cs[j].machines.length; m++) if (ms.indexOf(cs[j].machines[m]) < 0) ms.push(cs[j].machines[m])
            }
            ms.sort()
            var out = {}
            for (var f in newest) out[f] = newest[f]
            out.machines = ms
            return out
        })
    }
    // Where a limit is heading at its pace — the agent's forecast; the phone's
    // UsageView.windowForecast / creditForecast.
    function windowForecast(w, now) {
        if (w.renewed || !(w.projected > 0)) return ""
        if (w.runsOutAt > 0) return "at this pace: runs out " + planResets(w.runsOutAt, now) + " — before it resets"
        return "at this pace: about " + Math.floor(w.projected * 100) + "% at the reset — it lasts"
    }
    function creditForecast(c, now) {
        if (c.error) return ""
        if (c.runsOutAt > 0) return "at this pace: runs out " + planResets(c.runsOutAt, now) + " — before the refill"
        if (c.leftAtRefill >= 0) return "at this pace: about " + c.leftAtRefill.toFixed(1) + " DIEM left at the refill"
        return ""
    }
    function creditLine(c) {
        if (c.error) return c.error
        var parts = []
        if (c.balances.DIEM !== undefined) parts.push(Number(c.balances.DIEM).toFixed(2) + " DIEM left today")
        Object.keys(c.balances).sort().forEach(function(k) {
            if (k !== "DIEM" && Number(c.balances[k]) !== 0) parts.push(k + " " + Number(c.balances[k]).toFixed(2))
        })
        return parts.length ? parts.join(" · ") : "nothing left"
    }
    function planLimits(machine, l) {
        if (!l || typeof l !== "object") return null
        var ws = [], order = { five_hour: 0, seven_day: 1 }
        for (var k in (l.windows || {})) ws.push({ name: k, utilization: Number(l.windows[k].utilization) || 0, resetsAt: Date.parse(l.windows[k].resets_at) || 0,
                                                   projected: Number(l.windows[k].projected) || 0, runsOutAt: Date.parse(l.windows[k].runs_out_at) || 0 })
        ws.sort(function(a, b) { return (a.name in order ? order[a.name] : 2) - (b.name in order ? order[b.name] : 2) })
        if (ws.length === 0 && !l.status) return null
        return { machines: [machine], at: Date.parse(l.at) || 0, status: l.status || "", window: l.window || "", overage: !!l.overage, windows: ws }
    }
    // Once per account: machines whose windows reset at the same moments share
    // a subscription; the newest reading among them is shown.
    // By the 7-day window's reset where there is one (the phone's
    // UsageView.accounts): an old reading of the same account still has it,
    // while its 5-hour reset is long past.
    function planAccounts(all, now) {
        var groups = {}, keys = []
        for (var i = 0; i < all.length; i++) {
            var l = all[i]
            var week = l.windows.filter(function(w) { return w.name === "seven_day" })[0]
            var key = week ? "seven_day@" + Math.floor(week.resetsAt / 60000)
                : l.windows.map(function(w) { return w.name + "@" + Math.floor(w.resetsAt / 60000) }).sort().join(",")
            if (!(key in groups)) { groups[key] = []; keys.push(key) }
            groups[key].push(l)
        }
        var out = keys.map(function(k) {
            var ls = groups[k], newest = ls[0], machines = []
            for (var j = 0; j < ls.length; j++) {
                if (ls[j].at > newest.at) newest = ls[j]
                for (var m = 0; m < ls[j].machines.length; m++) if (machines.indexOf(ls[j].machines[m]) < 0) machines.push(ls[j].machines[m])
            }
            return planCurrent(Object.assign({}, newest, { machines: machines.sort() }), now)
        })
        return out.sort(function(a, b) { return b.at - a.at })
    }
    // A window whose reset has passed is renewed: its share was of a window
    // that is over, and a status about it no longer holds.
    function planCurrent(l, now) {
        var t = now === undefined ? Date.now() : now
        var ws = l.windows.map(function(w) {
            return w.resetsAt > 0 && w.resetsAt <= t ? Object.assign({}, w, { utilization: 0, renewed: true, projected: 0, runsOutAt: 0 }) : w
        })
        var over = ws.filter(function(w) { return w.name === l.window && w.renewed }).length > 0
        return Object.assign({}, l, { windows: ws, status: over ? "" : l.status })
    }
    function planWindowLabel(n) {
        return n === "five_hour" ? "5 hours" : n === "seven_day" ? "7 days" : n === "seven_day_opus" ? "7 days, Opus"
             : n === "seven_day_sonnet" ? "7 days, Sonnet" : String(n).replace(/_/g, " ")
    }
    function planResets(ms, now) {
        if (!ms) return "?"
        now = now || Date.now()
        var d = new Date(ms)
        var hm = ("0" + d.getHours()).slice(-2) + ":" + ("0" + d.getMinutes()).slice(-2)
        return ms - now < 20 * 3600000 ? hm : ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"][d.getDay()] + " " + hm
    }
    function planStatus(l, now) {
        var w = l.windows.filter(function(x) { return x.name === l.window })[0]
        var which = l.window ? " (" + planWindowLabel(l.window) + ")" : ""
        if (l.status === "rejected") return "limit reached" + which + (w ? " — back at " + planResets(w.resetsAt, now) : "")
        // Claude Code warns at thresholds of its own (50% of the 7-day window,
        // 90% of the 5-hour one): the share, not "close".
        if (l.status === "allowed_warning") return w ? "past " + Math.floor(w.utilization * 100) + "% of " + planWindowLabel(w.name) : "warned" + which
        return ""
    }
    function planAge(at, now) {
        if (!at) return "?"
        var m = Math.floor(((now || Date.now()) - at) / 60000)
        return m < 1 ? "just now" : m < 60 ? m + " min ago" : m < 48 * 60 ? Math.floor(m / 60) + " h ago" : Math.floor(m / 1440) + " d ago"
    }
    property var usageWaiting: []
    function loadUsage() {
        root.usageRows = null
        root.usageMissing = []
        root.usagePlans = []
        var since = usageSince(usageDays)
        root.usageHosts = oneEach(agentHosts).map(function(h) { return { name: h.name, address: h.address } })
        root.usageWaiting = usageHosts.map(function(h) { return h.name })
        if (usageHosts.length === 0) { root.usageRows = []; return }
        agentCall("agentGather", [usageHosts.map(function(h) { return h.address }).join("\n"),
                                  "/v1/usage" + (since ? "?since=" + since : "")])
    }
    function pumpUsage() {
        if (usageWaiting.length === 0) return
        var g = unwrap(callCore("agentGathered", []))
        if (!g || !Array.isArray(g.results)) return
        var rows = [], missing = [], waiting = [], limits = [], credits = []
        for (var i = 0; i < usageHosts.length; i++) {
            var h = usageHosts[i]
            var r = g.results.filter(function(x) { return x.address === h.address })[0]
            if (!r || !r.done) { waiting.push(h.name); continue }
            if (!r.body || !Array.isArray(r.body.rows)) { missing.push(h.name); continue }
            for (var j = 0; j < r.body.rows.length; j++) { var row = r.body.rows[j]; row.machine = h.name; rows.push(row) }
            var pl = planLimits(h.name, r.body.limits)
            if (pl) limits.push(pl)
            credits = credits.concat(usageCreditsOf(h.name, r.body.credits))
        }
        root.usageWaiting = waiting
        root.usageMissing = missing
        root.usagePlans = planAccounts(limits)
        root.usageCredits = creditKeys(credits)
        // Shown once something came, or everything did.
        if (rows.length > 0 || waiting.length === 0) root.usageRows = rows
    }
    Timer { interval: 300; repeat: true; running: usageDialog.visible && root.usageWaiting.length > 0; onTriggered: root.pumpUsage() }
    // Who asked, as a person reads it: "nothing.office" is "nothing"; "" is
    // the agent's own machine, counted under its name — the same device as
    // when it asks another machine.
    function usageDevice(r) { return r.by ? String(r.by).split(".")[0] : r.machine }
    function usageValue(l, m) { return m === "turns" ? l.turns : m === "cost" ? l.cost : m === "busy" ? l.busy : l.output }
    function usageCount(n) { return n >= 1e6 ? (n / 1e6).toFixed(1) + "M" : n >= 1e3 ? (n / 1e3).toFixed(1) + "k" : String(n) }
    function usageHours(ms) { var m = Math.floor(ms / 60000); return m >= 60 ? Math.floor(m / 60) + "h " + (m % 60) + "m" : m + "m" }
    function usageFormat(l, m) {
        return m === "turns" ? String(l.turns) : m === "cost" ? "$" + l.cost.toFixed(2) : m === "busy" ? usageHours(l.busy) : usageCount(l.output)
    }
    // Rows summed by key, largest first by the measure.
    function usageGroup(rows, key, m) {
        var by = {}, out = []
        for (var i = 0; i < rows.length; i++) {
            var r = rows[i], k = key(r), l = by[k]
            if (!l) { l = by[k] = { name: k, turns: 0, output: 0, input: 0, cost: 0, busy: 0 }; out.push(l) }
            l.turns += r.turns || 0
            l.output += r.output || 0
            l.input += (r.input || 0) + (r.cache_read || 0) + (r.cache_write || 0)
            l.cost += r.cost_usd || 0
            l.busy += r.busy_ms || 0
        }
        out.sort(function(a, b) { return usageValue(b, m) - usageValue(a, m) })
        return out
    }
    function usageSections() {
        var r = usageRows || [], m = usageMeasure
        return [
            { title: "WHO ASKED", tint: cPhosphor, lines: usageGroup(r, usageDevice, m) },
            // Per agent: a machine runs several sessions, and which of them
            // used what says more than the machine they share.
            { title: "WHICH AGENT", tint: cChartreuse, lines: usageGroup(r, function(x) { return x.machine + "/" + x.session }, m) },
            { title: "WHERE IT RAN", tint: cSky, lines: usageGroup(r, function(x) { return x.machine }, m) },
            { title: "MODEL", tint: cViolet, lines: usageGroup(r, function(x) { return x.model || "?" }, m) }
        ]
    }
    Dialog {
        id: usageDialog
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(620), root.width - root.sz(40))
        height: Math.min(root.sz(640), root.height - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cPhosphor }
        header: Item {}
        footer: Item {}
        contentItem: ColumnLayout {
            spacing: root.sz(10)
            RowLayout {
                Text { text: "USAGE"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5; Layout.fillWidth: true }
                Lnk { text: "CLOSE"; base: cBone; font.pixelSize: root.fs(11); onClicked: usageDialog.close() }
            }
            RowLayout {
                spacing: root.sz(14)
                Repeater {
                    model: [[1, "today"], [7, "7 days"], [30, "30 days"], [0, "all"]]
                    Lnk { required property var modelData
                          text: modelData[1]; base: root.usageDays === modelData[0] ? cPhosphor : cAsh; font.pixelSize: root.fs(10)
                          onClicked: { root.usageDays = modelData[0]; Qt.callLater(root.loadUsage) } }
                }
            }
            RowLayout {
                spacing: root.sz(14)
                Repeater {
                    model: [["output", "tokens out"], ["turns", "turns"], ["cost", "cost"], ["busy", "busy"]]
                    Lnk { required property var modelData
                          text: modelData[1]; base: root.usageMeasure === modelData[0] ? cPhosphor : cAsh; font.pixelSize: root.fs(10)
                          onClicked: root.usageMeasure = modelData[0] }
                }
            }
            // Where the subscription stands, whatever the period.
            Column {
                Layout.fillWidth: true
                visible: root.usagePlans.length > 0
                spacing: root.sz(4)
                Text { text: "PLAN LIMITS"; color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1; topPadding: root.sz(6) }
                Repeater {
                    model: root.usagePlans
                    Column {
                        id: plan
                        required property var modelData
                        width: parent.width
                        spacing: 2
                        Text { text: plan.modelData.machines.join(", ") + " · as of " + root.planAge(plan.modelData.at); color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9) }
                        Text { visible: text !== ""; text: root.planStatus(plan.modelData)
                               color: plan.modelData.status === "rejected" ? cRust : cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
                        Repeater {
                            model: plan.modelData.windows
                            Column {
                                id: pw
                                required property var modelData
                                width: plan.width
                                spacing: 2
                                RowLayout {
                                    width: parent.width
                                    Text { text: root.planWindowLabel(pw.modelData.name); color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11); Layout.fillWidth: true }
                                    Text { text: pw.modelData.renewed ? "started again " + root.planResets(pw.modelData.resetsAt) + " · no reading since"
                                                 : Math.floor(pw.modelData.utilization * 100) + "% · resets " + root.planResets(pw.modelData.resetsAt)
                                           color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                                }
                                Rectangle {
                                    width: parent.width; height: root.sz(5); radius: height / 2; color: cLine
                                    Rectangle { height: parent.height; radius: parent.radius
                                                color: root.planLevel(pw.modelData.utilization) === 2 ? cRust : root.planLevel(pw.modelData.utilization) === 1 ? cAmber : cPhosphor
                                                width: parent.width * Math.max(0, Math.min(1, pw.modelData.utilization)) }
                                }
                                Text { visible: text !== ""; text: root.windowForecast(pw.modelData)
                                       color: pw.modelData.runsOutAt > 0 ? cRust : cAsh; font.family: "monospace"; font.pixelSize: root.fs(9) }
                            }
                        }
                    }
                }
            }
            Column {
                Layout.fillWidth: true
                visible: root.usageCredits.length > 0
                spacing: root.sz(4)
                Text { text: "CREDITS"; color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1; topPadding: root.sz(6) }
                Repeater {
                    model: root.usageCredits
                    Column {
                        id: credit
                        required property var modelData
                        width: parent.width
                        spacing: 2
                        Text { text: credit.modelData.provider.charAt(0).toUpperCase() + credit.modelData.provider.slice(1) + " key " + credit.modelData.key
                                     + " · " + credit.modelData.machines.join(", ") + " · as of " + root.planAge(credit.modelData.at)
                               color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9) }
                        RowLayout {
                            width: parent.width
                            Text { text: root.creditLine(credit.modelData); color: credit.modelData.error ? cAmber : cBone
                                   font.family: "monospace"; font.pixelSize: root.fs(11); Layout.fillWidth: true }
                            Text { visible: credit.modelData.resetsAt > 0 && !credit.modelData.error
                                   text: "refills " + root.planResets(credit.modelData.resetsAt); color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                        }
                        Text { visible: text !== ""; text: root.creditForecast(credit.modelData)
                               color: credit.modelData.runsOutAt > 0 ? cRust : cAsh; font.family: "monospace"; font.pixelSize: root.fs(9) }
                    }
                }
            }
            Text { visible: root.usageRows === null; text: "asking the machines…"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11) }
            Text { visible: root.usageRows !== null && root.usageWaiting.length > 0; text: "still asking: " + root.usageWaiting.join(", ");
                   color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
            Text { visible: root.usageRows !== null && root.usageRows.length === 0 && root.usageWaiting.length === 0; text: "nothing used in this period"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11) }
            ScrollView {
                Layout.fillWidth: true; Layout.fillHeight: true
                visible: root.usageRows !== null && root.usageRows.length > 0
                clip: true
                Column {
                    width: usageDialog.availableWidth - root.sz(12)
                    spacing: root.sz(6)
                    Repeater {
                        model: root.usageRows ? root.usageSections() : []
                        Column {
                            id: usec
                            required property var modelData
                            width: parent.width
                            spacing: root.sz(6)
                            Text { text: modelData.title; color: modelData.tint; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1; topPadding: root.sz(8) }
                            Repeater {
                                model: modelData.lines
                                Column {
                                    id: uline
                                    required property var modelData
                                    property real peak: {
                                        var ls = usec.modelData.lines, t = 0
                                        for (var i = 0; i < ls.length; i++) t = Math.max(t, root.usageValue(ls[i], root.usageMeasure))
                                        return t > 0 ? t : 1
                                    }
                                    width: parent.width
                                    spacing: 2
                                    RowLayout {
                                        width: parent.width
                                        Text { text: uline.modelData.name; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11); elide: Text.ElideRight; Layout.fillWidth: true }
                                        Text { text: root.usageFormat(uline.modelData, root.usageMeasure); color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                                    }
                                    Rectangle {
                                        width: parent.width; height: root.sz(5); radius: height / 2; color: cLine
                                        Rectangle { height: parent.height; radius: parent.radius
                                                    color: usec.modelData.tint
                                                    width: parent.width * Math.max(0, Math.min(1, root.usageValue(uline.modelData, root.usageMeasure) / uline.peak)) }
                                    }
                                    Text {
                                        text: uline.modelData.turns + " turns · " + root.usageCount(uline.modelData.output) + " out · " + root.usageCount(uline.modelData.input) + " in"
                                              + (uline.modelData.cost > 0 ? " · $" + uline.modelData.cost.toFixed(2) : "") + " · " + root.usageHours(uline.modelData.busy)
                                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9)
                                    }
                                }
                            }
                        }
                    }
                }
            }
            Text { visible: root.usageMissing.length > 0; text: "not reached: " + root.usageMissing.join(", "); color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
        }
    }

    // The read-aloud voice: what reads now, and the natural one set up in one
    // click (agentVoice) — Piper and an English voice, downloaded by the core.
    property var voice: null             // agentVoice's state
    function openVoice() {
        root.voice = unwrap(callCore("agentVoice", ["state"]))
        voiceDialog.open()
    }
    function voiceAction(action) {
        var r = agentCall("agentVoice", [action])
        if (r) root.voice = r
    }
    function voiceText(v) {
        if (!v) return ""
        if (v.busy) return (v.step || "working") + "…"
        if (v.error) return "Could not set it up: " + v.error
        if (v.installed) return "Natural voice: Piper, " + v.voice + ". Replies are read with it."
        return "Replies are read with " + (v.engine === "spd-say" ? "speech-dispatcher (espeak), which sounds robotic"
                                                              : "nothing: no speech engine was found") + "."
    }
    Timer {
        interval: 700; repeat: true
        running: voiceDialog.visible && root.voice !== null && root.voice.busy
        onTriggered: root.voice = root.unwrap(root.callCore("agentVoice", ["state"]))
    }
    Dialog {
        id: voiceDialog
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(520), root.width - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cSky }
        header: Item {}
        footer: Item {}
        contentItem: ColumnLayout {
            spacing: root.sz(14)
            Text { text: "READ-ALOUD VOICE"; color: cSky; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
            Text {
                Layout.fillWidth: true; wrapMode: Text.Wrap
                text: root.voiceText(root.voice)
                color: root.voice && root.voice.error ? cRust : cBone; font.family: "monospace"; font.pixelSize: root.fs(12)
            }
            Text {
                Layout.fillWidth: true; wrapMode: Text.Wrap
                visible: root.voice !== null && !root.voice.installed && !root.voice.busy
                text: "Set up a natural voice: Piper, an offline speech engine, with an English voice — about 90 MB, downloaded once into ~/.local/share/shrooms/piper. Nothing is installed system-wide."
                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
            }
            RowLayout {
                Layout.alignment: Qt.AlignRight
                spacing: root.sz(20)
                Lnk { visible: root.voice !== null && root.voice.installed && !root.voice.busy; text: "remove"; base: cAsh; font.pixelSize: root.fs(12)
                      onClicked: root.voiceAction("remove") }
                Lnk { visible: root.voice !== null && root.voice.installed && !root.voice.busy; text: "▶ try"; base: cSky; font.pixelSize: root.fs(12)
                      onClicked: root.agentCall("agentSpeak", ["say", "This is how replies will sound.", "en"]) }
                Lnk { visible: root.voice !== null && !root.voice.installed && !root.voice.busy; text: "SET UP"; base: cPhosphor; font.pixelSize: root.fs(12)
                      onClicked: root.voiceAction("setup") }
                Lnk { text: "CLOSE"; base: cBone; font.pixelSize: root.fs(12); onClicked: voiceDialog.close() }
            }
        }
    }

    // Asks before deleting, and says what is lost and what is not.
    Dialog {
        id: deleteDialog
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(460), root.width - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cRust }
        header: Item {}
        footer: Item {}
        contentItem: ColumnLayout {
            spacing: root.sz(14)
            Text {
                Layout.fillWidth: true; wrapMode: Text.Wrap
                text: root.agentOpen ? "Delete session \"" + root.agentOpen.session + "\" on " + root.agentOpen.name + "?" : ""
                color: cBone; font.family: "monospace"; font.pixelSize: root.fs(14)
            }
            Text {
                Layout.fillWidth: true; wrapMode: Text.Wrap
                text: root.deleteSessionText(root.agentInfo ? root.agentInfo.state : "idle")
                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
            }
            RowLayout {
                Layout.alignment: Qt.AlignRight
                spacing: root.sz(20)
                Lnk { text: "CANCEL"; base: cBone; font.pixelSize: root.fs(12); onClicked: deleteDialog.close() }
                Lnk { text: "DELETE"; base: cRust; font.pixelSize: root.fs(12)
                      onClicked: if (root.deleteOpenSession()) deleteDialog.close() }
            }
        }
    }
    Dialog {
        id: filesDialog
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(560), root.width - root.sz(40))
        height: Math.min(root.sz(600), root.height - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cLine }
        header: Item {}
        footer: Item {}
        contentItem: ScrollView {
            clip: true
            contentWidth: availableWidth
            ColumnLayout {
                // Clear of the scroll bar, which sits over the right edge and took
                // the clicks meant for the × beside each sender.
                width: parent.width - root.sz(18)
                spacing: root.sz(8)
                Text { text: "FILES · " + (root.agentOpen ? root.agentOpen.session : ""); color: cPhosphor
                       font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
                FilesEditor { Layout.fillWidth: true }
                RowLayout {
                    Layout.alignment: Qt.AlignRight
                    Layout.topMargin: root.sz(10)
                    Lnk { text: "CLOSE"; base: cBone; font.pixelSize: root.fs(12); onClicked: filesDialog.close() }
                }
            }
        }
    }
    // While a voice note records (toggleRecording): for whom, for how long;
    // neither Escape nor a click outside closes it, since either would throw
    // away what was said or leave it recording unseen.
    Dialog {
        id: recordDialog
        objectName: "recordDialog"
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(460), root.width - root.sz(40))
        padding: root.sz(24)
        closePolicy: Popup.NoAutoClose
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.7) }
        background: Rectangle { color: cPanel; radius: root.sz(14); border.color: cRust }
        header: Item {}
        footer: Item {}
        contentItem: ColumnLayout {
            spacing: root.sz(12)
            RowLayout {
                Layout.alignment: Qt.AlignHCenter
                spacing: root.sz(10)
                Pulse { tint: cRust; width: root.sz(14) }
                Text { text: "RECORDING  " + root.recordClock(); color: cRust; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
            }
            Text { Layout.alignment: Qt.AlignHCenter; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(18)
                   text: "for " + (root.recordingFor ? root.recordingFor.session : "") }
            Text { Layout.alignment: Qt.AlignHCenter; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                   text: "on " + (root.recordingFor ? root.recordingFor.name : "") }
            Rectangle {
                objectName: "recordSend"
                Layout.fillWidth: true
                Layout.topMargin: root.sz(8)
                Layout.preferredHeight: root.sz(72)
                radius: root.sz(12)
                color: sendArea.containsMouse ? Qt.lighter(cPhosphor, 1.15) : cPhosphor
                Text { anchors.centerIn: parent; text: "■  STOP AND SEND"; color: cVoid; font.family: "monospace"; font.pixelSize: root.fs(15); font.bold: true }
                MouseArea { id: sendArea; anchors.fill: parent; hoverEnabled: true; cursorShape: Qt.PointingHandCursor; onClicked: root.stopAndSend() }
            }
            Lnk {
                objectName: "recordCancel"
                Layout.alignment: Qt.AlignHCenter
                Layout.topMargin: root.sz(6)
                text: "cancel"; base: cAsh; font.pixelSize: root.fs(12)
                onClicked: root.cancelRecording()
            }
        }
    }
    // Every setting of the open session in one place, in four groups; each
    // row says what it is now and opens the way to change it.
    // Every setting of the open session in one place, in four groups. A row
    // says what it is now; clicked, its editor opens under it, one at a time
    // (the owner, 2026-12-20: a dialog over the settings for each one was a
    // window too many). Only delete still asks in a dialog of its own.
    Dialog {
        id: settingsDialog
        objectName: "settingsDialog"
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(660), root.width - root.sz(40))
        height: Math.min(root.sz(720), root.height - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cLine }
        header: Item {}
        footer: Item {}
        // The row whose editor is open, "" for none.
        property string row: ""
        onClosed: row = ""
        // A row clicked: its editor closes if open, or is made ready and opens.
        function toggle(r, ready) { if (row === r) row = ""; else Qt.callLater(ready || function() { root.settingAt(r) }) }
        readonly property var info: root.agentInfo
        contentItem: ScrollView {
            clip: true
            contentWidth: availableWidth
            ColumnLayout {
                width: parent ? parent.width - root.sz(18) : 0
                spacing: root.sz(6)
                RowLayout {
                    Layout.fillWidth: true
                    Text { text: "SETTINGS · " + (root.agentOpen ? root.agentOpen.session : ""); color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5; Layout.fillWidth: true }
                    Lnk { text: "close"; base: cAsh; onClicked: settingsDialog.close() }
                }
                SettingsHead { text: "HOW IT WORKS" }
                SettingRow { visible: !(settingsDialog.info && settingsDialog.info.caps && !settingsDialog.info.caps.approve)
                             readonly property bool on: !!(settingsDialog.info && settingsDialog.info.auto_approve)
                             label: "approvals"; value: on ? "auto-approve: runs tools without asking" : "asks first"; tint: on ? cAmber : cBone
                             toggle: true; onActivate: root.setAutoApprove(!on) }
                SettingRow { visible: root.whileWorkingNow !== ""; name: "whileWorking"
                             label: "a message while it works"; value: root.whileWorkingNow === "queue" ? "queues after its turn" : "steers, at its next step"
                             tint: root.whileWorkingNow === "queue" ? cAmber : cBone; toggle: true; onActivate: Qt.callLater(root.switchWhileWorking) }
                SettingRow { readonly property bool on: root.autoPlayOn(root.agentOpen)
                             label: "read replies aloud"; value: on ? "on" : "off"; toggle: true; onActivate: root.setAutoPlay(root.agentOpen, !on) }
                SettingRow { key: "routines"; name: "routinesLink"; label: "routines"; value: root.routinesSummary()
                             onActivate: settingsDialog.toggle(key, function() { root.loadSessionRoutines(); root.routineDraft = null; root.settingAt("routines") }) }
                SettingEditor { row: "routines"
                    Text { Layout.fillWidth: true; wrapMode: Text.Wrap; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                           text: "What it does on its own, on a schedule. A check is a command run first without the model; it is woken only when the check printed something new, and is sent the prompt with what it printed. Without a check, the prompt is sent every time." }
                    Repeater {
                        model: root.routineDraft === null ? root.sessRoutines : []
                        delegate: ColumnLayout {
                            id: rline
                            required property var modelData
                            Layout.fillWidth: true
                            spacing: 2
                            RowLayout {
                                Layout.fillWidth: true
                                spacing: root.sz(10)
                                Text { text: "⏱ " + rline.modelData.title; color: root.routineOn(rline.modelData) ? cBone : cAsh
                                       font.family: "monospace"; font.pixelSize: root.fs(12); Layout.fillWidth: true; elide: Text.ElideRight }
                                Lnk { objectName: "routineRunNow"; text: "run now"; base: cPhosphor; font.pixelSize: root.fs(10)
                                      onClicked: Qt.callLater(root.runRoutineNow, rline.modelData) }
                                Lnk { text: "edit"; base: cSky; font.pixelSize: root.fs(10); onClicked: root.editRoutine(rline.modelData) }
                                Lnk { text: root.routineOn(rline.modelData) ? "pause" : "resume"; base: cAsh; font.pixelSize: root.fs(10)
                                      onClicked: Qt.callLater(root.setRoutineOn, rline.modelData, !root.routineOn(rline.modelData)) }
                                Lnk { text: "remove"; base: cRust; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.removeRoutine, rline.modelData) }
                            }
                            Text { text: root.routineWhen(rline.modelData) + " · " + root.routineNext(rline.modelData)
                                   color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            Text { text: "last: " + root.routineLast(rline.modelData); Layout.fillWidth: true; elide: Text.ElideRight
                                   color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            RowLayout {
                                visible: !!rline.modelData.checks_off
                                spacing: root.sz(10)
                                Text { text: "its check does not run: the session wrote it, outside a cage"; color: cAmber
                                       font.family: "monospace"; font.pixelSize: root.fs(10) }
                                Lnk { text: "read and allow ›"; base: cAmber; font.pixelSize: root.fs(10); onClicked: root.editRoutine(rline.modelData) }
                            }
                        }
                    }
                    Lnk { visible: root.routineDraft === null; objectName: "addRoutine"; text: "+ add a routine"; base: cPhosphor; font.pixelSize: root.fs(11)
                          onClicked: root.newRoutine() }
                    // The routine being written.
                    GridLayout {
                        visible: root.routineDraft !== null
                        Layout.fillWidth: true
                        columns: 2
                        columnSpacing: root.sz(12)
                        rowSpacing: root.sz(8)
                        Text { text: "title"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                        TextField { id: rdTitle; objectName: "routineTitle"; Layout.fillWidth: true; color: cBone; font.family: "monospace"
                                    text: root.routineDraft ? root.routineDraft.title : ""; placeholderText: "GitHub"; placeholderTextColor: cAsh
                                    background: Rectangle { color: cPanel; border.color: rdTitle.activeFocus ? cPhosphor : cLine; radius: 6 } }
                        Text { text: "first"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                        TextField { id: rdStart; Layout.fillWidth: true; color: cBone; font.family: "monospace"
                                    text: root.routineDraft ? root.routineDraft.start : ""; placeholderText: "2026-12-22 08:00"; placeholderTextColor: cAsh
                                    background: Rectangle { color: cPanel; border.color: rdStart.activeFocus ? cPhosphor : cLine; radius: 6 } }
                        Text { text: "repeat"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                        RowLayout {
                            id: rdFreq
                            property string freq: root.routineDraft ? root.routineDraft.freq : "daily"
                            spacing: root.sz(12)
                            Repeater {
                                model: [["", "once"], ["daily", "daily"], ["weekly", "weekly"], ["monthly", "monthly"], ["yearly", "yearly"]]
                                delegate: Lnk { required property var modelData; text: modelData[1]; font.pixelSize: root.fs(11)
                                                base: rdFreq.freq === modelData[0] ? cPhosphor : cAsh; font.underline: rdFreq.freq === modelData[0]
                                                onClicked: rdFreq.freq = modelData[0] }
                            }
                            Text { visible: rdFreq.freq !== ""; text: "every"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            TextField { id: rdEvery; visible: rdFreq.freq !== ""; Layout.preferredWidth: root.sz(44); color: cBone; font.family: "monospace"
                                        text: root.routineDraft ? String(root.routineDraft.interval) : "1"
                                        background: Rectangle { color: cPanel; border.color: cLine; radius: 6 } }
                        }
                        Text { text: "check"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); Layout.alignment: Qt.AlignTop }
                        TextArea { id: rdChecks; objectName: "routineChecks"; Layout.fillWidth: true; Layout.preferredHeight: root.sz(60)
                                   color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11); wrapMode: TextEdit.Wrap
                                   text: root.routineDraft ? root.routineDraft.checks : ""
                                   placeholderText: "optional: a command, one a line, e.g. ~/routines/github/check.sh ~/routines/github/watch.txt"
                                   placeholderTextColor: cAsh
                                   background: Rectangle { color: cPanel; border.color: rdChecks.activeFocus ? cPhosphor : cLine; radius: 6 } }
                        Text { text: "prompt"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); Layout.alignment: Qt.AlignTop }
                        TextArea { id: rdPrompt; objectName: "routinePrompt"; Layout.fillWidth: true; Layout.preferredHeight: root.sz(110)
                                   color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11); wrapMode: TextEdit.Wrap
                                   text: root.routineDraft ? root.routineDraft.prompt : ""
                                   placeholderText: "what it is asked when it runs"; placeholderTextColor: cAsh
                                   background: Rectangle { color: cPanel; border.color: rdPrompt.activeFocus ? cPhosphor : cLine; radius: 6 } }
                    }
                    RowLayout {
                        visible: root.routineDraft !== null
                        Layout.alignment: Qt.AlignRight
                        spacing: root.sz(20)
                        Lnk { text: "CANCEL"; base: cBone; font.pixelSize: root.fs(12); onClicked: root.routineDraft = null }
                        Lnk { objectName: "routineSave"; text: "SAVE"; base: cPhosphor; font.pixelSize: root.fs(12)
                              onClicked: {
                                  var d = root.routineDraft
                                  Qt.callLater(root.saveRoutine, { id: d.id, title: rdTitle.text, start: rdStart.text, freq: rdFreq.freq,
                                                                   interval: rdEvery.text, checks: rdChecks.text, prompt: rdPrompt.text, enabled: d.enabled })
                              } }
                    }
                }
                SettingsHead { text: "WHAT IT IS" }
                SettingRow { key: "name"; label: "name"; value: root.agentOpen ? root.agentOpen.session : ""
                             onActivate: settingsDialog.toggle(key, root.askRename) }
                SettingEditor { row: "name"
                    TextField {
                        id: renameField; Layout.fillWidth: true; color: cBone; font.family: "monospace"
                        background: Rectangle { color: cPanel; border.color: renameField.activeFocus ? cPhosphor : cLine; radius: 6 }
                        onAccepted: if (root.renameOpenSession(text)) settingsDialog.close()
                    }
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "Letters, digits, dot, dash and underscore. Its history and what it is doing go with it."
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    RowLayout {
                        Layout.alignment: Qt.AlignRight
                        spacing: root.sz(20)
                        Lnk { text: "RENAME"; base: cPhosphor; font.pixelSize: root.fs(12)
                              onClicked: if (root.renameOpenSession(renameField.text)) settingsDialog.close() }
                    }
                }
                SettingRow { key: "model"; name: "modelLink"; label: "model"
                             value: settingsDialog.info && settingsDialog.info.model_setting ? root.shortModel(settingsDialog.info.model_setting) + " (chosen)"
                                  : "machine's default" + (settingsDialog.info && settingsDialog.info.model ? " (" + root.shortModel(settingsDialog.info.model) + ")" : "")
                             onActivate: settingsDialog.toggle(key, root.askModel) }
                SettingEditor { row: "model"
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "Now: " + (root.agentInfo && root.agentInfo.model ? root.agentInfo.model : "not known yet")
                              + (root.agentInfo && root.agentInfo.model_setting ? ", chosen" : ", its machine's default")
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    TextField {
                        id: modelField; objectName: "modelField"; Layout.fillWidth: true; color: cBone; font.family: "monospace"
                        background: Rectangle { color: cPanel; border.color: modelField.activeFocus ? cSky : cLine; radius: 6 }
                        onAccepted: if (root.setModelOpenSession(text)) settingsDialog.row = ""
                    }
                    Flow {
                        Layout.fillWidth: true
                        spacing: root.sz(8)
                        Repeater {
                            model: root.modelsSeen
                            delegate: Text {
                                id: mchip
                                required property var modelData
                                text: mchip.modelData
                                color: cSky; font.family: "monospace"; font.pixelSize: root.fs(10)
                                leftPadding: root.sz(10); rightPadding: root.sz(10); topPadding: root.sz(5); bottomPadding: root.sz(5)
                                Rectangle { anchors.fill: parent; z: -1; radius: root.sz(10); color: "transparent"; border.color: cLine }
                                MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor; onClicked: modelField.text = mchip.modelData }
                            }
                        }
                    }
                    RowLayout {
                        visible: root.gatewayOffered
                        Layout.fillWidth: true
                        spacing: root.sz(12)
                        Lnk { visible: !root.gatewaySet; text: "CONNECT AI GATEWAY"; base: cSky; font.pixelSize: root.fs(11)
                              onClicked: root.connectGateway() }
                        Lnk { text: "OPEN AI GATEWAY"; base: cAsh; font.pixelSize: root.fs(11)
                              onClicked: root.openGateway() }
                        Lnk { text: "INSTALL IT"; base: cAsh; font.pixelSize: root.fs(11)
                              onClicked: root.installGateway() }
                        Text {
                            Layout.fillWidth: true; wrapMode: Text.Wrap
                            text: root.gatewayNote || (root.gatewaySet ? (root.modelsSeen.some(function(m) { return m.indexOf("basecamp/") === 0 })
                                                                            ? "basecamp/… models go through AI Gateway, on the route it picks; the cage never holds its token."
                                                                            : "AI Gateway has no models yet: add a model source in it, then connect again.")
                                                       : "Run this session on models from AI Gateway.")
                            color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                        }
                    }
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: (root.agentInfo && root.agentInfo.harness === "pi"
                               ? "As pi names it: provider/model, e.g. venice/claude-haiku-5-5."
                               : "As Claude Code takes it: haiku, sonnet, opus, or a full model name.")
                              + " It is stopped, and your next message carries on in the same conversation on the new model."
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    RowLayout {
                        Layout.alignment: Qt.AlignRight
                        spacing: root.sz(20)
                        Lnk { visible: !!(root.agentInfo && root.agentInfo.model_setting); text: "DEFAULT"; base: cAsh; font.pixelSize: root.fs(12)
                              onClicked: if (root.setModelOpenSession("")) settingsDialog.row = "" }
                        Lnk { text: "SET"; base: cSky; font.pixelSize: root.fs(12)
                              onClicked: if (root.setModelOpenSession(modelField.text)) settingsDialog.row = "" }
                    }
                }
                SettingRow { key: "skills"; name: "rolesLink"; label: "skills"
                             readonly property int n: settingsDialog.info ? (settingsDialog.info.skills || []).length : 0
                             value: n === 0 ? "not said" : (settingsDialog.info.skills || []).map(function(x) { return x.name }).join(", ")
                             onActivate: settingsDialog.toggle(key, root.askRoles) }
                SettingEditor { row: "skills"
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "GOOD AT — a line each: name: what it means #tags"
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1
                    }
                    TextArea {
                        id: rolesSkills; objectName: "rolesSkills"; Layout.fillWidth: true; Layout.preferredHeight: root.sz(110)
                        color: cBone; font.family: "monospace"; font.pixelSize: root.fs(12); wrapMode: TextEdit.Wrap
                        placeholderText: "Basecamp apps: QML views and core modules #basecamp #qml"
                        placeholderTextColor: cAsh
                        background: Rectangle { color: cPanel; border.color: rolesSkills.activeFocus ? cSky : cLine; radius: 6 }
                    }
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "RESPONSIBLE FOR — what it may do without asking you, a line each"
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1
                    }
                    TextArea {
                        id: rolesDuties; objectName: "rolesDuties"; Layout.fillWidth: true; Layout.preferredHeight: root.sz(80)
                        color: cBone; font.family: "monospace"; font.pixelSize: root.fs(12); wrapMode: TextEdit.Wrap
                        placeholderText: "publishes to the LAN repos"
                        placeholderTextColor: cAsh
                        background: Rectangle { color: cPanel; border.color: rolesDuties.activeFocus ? cSky : cLine; radius: 6 }
                    }
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "On its card for other agents to read: they ask the one whose skills fit. Only you set these; a session cannot set its own."
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    RowLayout {
                        Layout.alignment: Qt.AlignRight
                        spacing: root.sz(20)
                        Lnk { objectName: "rolesSave"; text: "SET"; base: cSky; font.pixelSize: root.fs(12)
                              onClicked: if (root.setRolesOpenSession(rolesSkills.text, rolesDuties.text)) settingsDialog.row = "" }
                    }
                }
                SettingsHead { text: "WHO REACHES IT" }
                SettingRow { key: "meshes"; name: "meshesLink"; label: "meshes"
                             value: settingsDialog.info && (settingsDialog.info.meshes || []).length ? "only " + settingsDialog.info.meshes.join(", ") : "every mesh of its machine"
                             onActivate: settingsDialog.toggle(key, root.openMeshes) }
                SettingEditor { row: "meshes"
                    Text { Layout.fillWidth: true; wrapMode: Text.Wrap; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    text: "From a mesh not ticked, this session does not exist: not listed, opened, asked or sent files. None ticked is every mesh." }
                    Repeater {
                        model: root.machineMeshes
                        delegate: Lnk {
                            required property var modelData
                            readonly property bool on: root.meshesPicked.indexOf(modelData) >= 0
                            text: (on ? "[x] " : "[ ] ") + modelData; base: on ? cSky : cBone; font.pixelSize: root.fs(12)
                            onClicked: root.meshesPicked = root.meshesToggle(root.machineMeshes, root.meshesPicked, modelData)
                }
                  }
                    RowLayout {
                        Layout.alignment: Qt.AlignRight
                        spacing: root.sz(20)
                        Lnk { text: "SAVE"; base: cPhosphor; font.pixelSize: root.fs(12); onClicked: if (root.saveMeshes()) settingsDialog.row = "" }
                    }
                }
                SettingRow { key: "cage"; name: "cageLink"; label: "cage"
                             value: settingsDialog.info && settingsDialog.info.cage ? "caged: " + root.cageWords(settingsDialog.info.cage) : "not caged"
                             tint: settingsDialog.info && settingsDialog.info.cage ? cViolet : cBone
                             onActivate: settingsDialog.toggle(key, root.askCage) }
                SettingEditor { row: "cage"
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: root.cageStatus === null ? "This machine's agent has no podman, or is too old to cage sessions."
                            : root.cageNote(root.cageStatus) + " Its process is stopped and the conversation carries on in the cage with the next message"
                              + (!!(root.agentInfo && root.agentInfo.cage) ? "; a cage changed or left is deleted, with what was installed in it." : ".")
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    CageOptions { forSession: true; visible: root.cageStatus !== null; Layout.fillWidth: true }
                    // Its cage's memory and CPUs, set on the cage that exists: not made
                    // again, so what was installed in it stays (a nix, a toolchain).
                    ColumnLayout {
                        objectName: "cageLimits"
                        visible: !!(root.agentInfo && root.agentInfo.cage)
                        Layout.fillWidth: true
                        spacing: root.sz(6)
                        Text {
                            Layout.fillWidth: true; wrapMode: Text.Wrap
                            text: "RESOURCES — set on its cage as it is, nothing reinstalled. Empty is the machine's ("
                                  + (root.agentInfo && root.agentInfo.cage ? (root.agentInfo.cage.machine_memory || "no limit") + ", "
                                     + (root.agentInfo.cage.machine_cpus || "all") + " CPUs" : "") + ")."
                            color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                        }
                        RowLayout {
                            spacing: root.sz(8)
                            Text { text: "memory"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            TextField {
                                id: limitMemory; objectName: "limitMemory"; Layout.preferredWidth: root.sz(90)
                                text: root.agentInfo && root.agentInfo.cage ? (root.agentInfo.cage.memory || "") : ""
                                placeholderText: "e.g. 16g"; placeholderTextColor: cAsh; color: cBone; font.family: "monospace"
                                background: Rectangle { color: cPanel; border.color: limitMemory.activeFocus ? cPhosphor : cLine; radius: 6 }
                            }
                            Text { text: "CPUs"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            TextField {
                                id: limitCpus; objectName: "limitCpus"; Layout.preferredWidth: root.sz(60)
                                text: root.agentInfo && root.agentInfo.cage ? (root.agentInfo.cage.cpus || "") : ""
                                placeholderText: "e.g. 8"; placeholderTextColor: cAsh; color: cBone; font.family: "monospace"
                                background: Rectangle { color: cPanel; border.color: limitCpus.activeFocus ? cPhosphor : cLine; radius: 6 }
                            }
                            Lnk { text: "SET"; base: cPhosphor; font.pixelSize: root.fs(11)
                                  onClicked: root.setCageLimits(limitMemory.text, limitCpus.text) }
                        }
                    }
                    Text {
                        visible: root.agentWorking
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "It is working: move it once it is idle."
                        color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    RowLayout {
                        Layout.alignment: Qt.AlignRight
                        spacing: root.sz(20)
                        Lnk { visible: !!(root.agentInfo && root.agentInfo.cage); text: "TAKE OUT"; base: cRust; font.pixelSize: root.fs(12)
                              onClicked: if (root.cageOpenSession(false)) settingsDialog.row = "" }
                        Lnk { visible: root.cageStatus !== null; text: !!(root.agentInfo && root.agentInfo.cage) ? "CHANGE" : "MOVE INTO THE CAGE"; base: cPhosphor; font.pixelSize: root.fs(12)
                              onClicked: if (root.cageOpenSession(true)) settingsDialog.row = "" }
                    }
                }
                SettingRow { key: "caged"; name: "acceptCagedLink"; label: "tasks from caged agents"
                             readonly property int held: settingsDialog.info && settingsDialog.info.task_requests ? settingsDialog.info.task_requests.length : 0
                             readonly property int named: settingsDialog.info && settingsDialog.info.accept_caged_from ? settingsDialog.info.accept_caged_from.length : 0
                             value: (settingsDialog.info && settingsDialog.info.accept_caged ? "from every cage" : named > 0 ? "from " + named + " by name" : "none")
                                    + (held > 0 ? " · " + held + " asking" : "")
                             tint: held > 0 ? cAmber : cBone
                             onActivate: settingsDialog.toggle(key) }
                SettingEditor { row: "caged"; CagedEditor { Layout.fillWidth: true } }
                SettingRow { key: "files"; label: "files from other agents"
                             readonly property int from: settingsDialog.info && settingsDialog.info.accept_files_from ? settingsDialog.info.accept_files_from.length : 0
                             readonly property int asking: settingsDialog.info && settingsDialog.info.file_requests ? settingsDialog.info.file_requests.length : 0
                             value: (from > 0 ? "from " + from : "none allowed") + (asking > 0 ? " · " + asking + " asking" : "")
                             tint: asking > 0 ? cAmber : cBone
                             onActivate: settingsDialog.toggle(key, function() { root.loadDropped(); root.settingAt("files") }) }
                SettingEditor { row: "files"; FilesEditor { Layout.fillWidth: true } }
                // The careful ones, last and apart.
                Rectangle { Layout.fillWidth: true; Layout.topMargin: root.sz(14); height: 1; color: cRust; opacity: 0.6 }
                SettingsHead { text: "CAREFUL"; color: cRust }
                SettingRow { key: "fresh"; name: "newConversationLink"; label: "new conversation"; value: "start over: forgets this conversation's context"
                             onActivate: settingsDialog.toggle(key) }
                SettingEditor { row: "fresh"
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "A new conversation: none of its earlier context. Its name, model, settings and role stay, and the old conversation stays in its history."
                              + (!!(root.agentInfo && root.agentInfo.cage) ? " Its working folder is cleared, moved aside for 30 days, but for dot-files, AGENTS.md and what .keep lists; what is installed in its cage stays."
                                                   : " Its folder is not touched.")
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    CheckBox {
                        objectName: "freshByAgentsBox"
                        checked: !!(root.agentInfo && root.agentInfo.fresh_by_agents)
                        text: "Other agents may start it fresh with a task they send. Off, only you can."
                        onToggled: if (!root.setFreshByAgents(checked)) checked = !checked
                    }
                    RowLayout {
                        Layout.alignment: Qt.AlignRight
                        spacing: root.sz(20)
                        Lnk { objectName: "freshConfirm"; text: "START FRESH"; base: cRust; font.pixelSize: root.fs(12)
                              onClicked: if (root.freshOpenSession()) settingsDialog.close() }
                    }
                }
                SettingRow { key: "restart"; label: "restart"; value: "stop its process and resume the conversation"
                             onActivate: settingsDialog.toggle(key) }
                SettingEditor { row: "restart"
                    Text {
                            Layout.fillWidth: true; wrapMode: Text.Wrap
                            text: "Ends its process — what it is doing now is lost — and starts it again on the same conversation."
                            color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                    }
                    RowLayout {
                        Layout.alignment: Qt.AlignRight
                        Lnk { text: "RESTART"; base: cRust; font.pixelSize: root.fs(12)
                              onClicked: if (root.restartOpenSession()) settingsDialog.close() }
                    }
                }
                SettingRow { label: "delete"; value: "remove the session"; tint: cRust; onActivate: { settingsDialog.close(); Qt.callLater(root.askDelete) } }
            }
        }
    }
    Dialog {
        id: cagedDialog
        objectName: "cagedDialog"
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(560), root.width - root.sz(40))
        height: Math.min(root.sz(600), root.height - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cLine }
        header: Item {}
        footer: Item {}
        contentItem: ScrollView {
            clip: true
            contentWidth: availableWidth
            ColumnLayout {
                // Clear of the scroll bar, which sits over the right edge and took
                // the clicks meant for the × beside each sender.
                width: parent.width - root.sz(18)
                spacing: root.sz(8)
                Text { text: "CAGED TASKS · " + (root.agentOpen ? root.agentOpen.session : ""); color: cPhosphor
                       font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
                CagedEditor { Layout.fillWidth: true }
                RowLayout {
                    Layout.alignment: Qt.AlignRight
                    Layout.topMargin: root.sz(10)
                    Lnk { text: "CLOSE"; base: cBone; font.pixelSize: root.fs(12); onClicked: cagedDialog.close() }
                }
            }
        }
    }
    Dialog {
        id: restartDialog
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(460), root.width - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cRust }
        header: Item {}
        footer: Item {}
        contentItem: ColumnLayout {
            spacing: root.sz(14)
            Text {
                Layout.fillWidth: true; wrapMode: Text.Wrap
                text: root.agentOpen ? "Restart session \"" + root.agentOpen.session + "\" on " + root.agentOpen.name + "?" : ""
                color: cBone; font.family: "monospace"; font.pixelSize: root.fs(14)
            }
            Text {
                Layout.fillWidth: true; wrapMode: Text.Wrap
                text: "Ends its process — what it is doing now is lost — and starts it again on the same conversation."
                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
            }
            RowLayout {
                Layout.alignment: Qt.AlignRight
                spacing: root.sz(20)
                Lnk { text: "CANCEL"; base: cBone; font.pixelSize: root.fs(12); onClicked: restartDialog.close() }
                Lnk { text: "RESTART"; base: cRust; font.pixelSize: root.fs(12)
                      onClicked: if (root.restartOpenSession()) restartDialog.close() }
            }
        }
    }
    // A search result from before this agent had the conversation: no event to
    // jump to, so it is shown whole.
    Dialog {
        id: readingDialog
        modal: true
        anchors.centerIn: parent
        width: Math.min(root.sz(640), root.width - root.sz(40))
        height: Math.min(root.sz(520), root.height - root.sz(40))
        padding: root.sz(20)
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        Overlay.modal: Rectangle { color: Qt.rgba(0, 0, 0, 0.6) }
        background: Rectangle { color: cPanel; radius: root.sz(12); border.color: cSky }
        header: Item {}
        footer: Item {}
        contentItem: ColumnLayout {
            spacing: root.sz(10)
            RowLayout {
                Text {
                    Layout.fillWidth: true
                    text: root.reading ? [root.reading.role === "user" ? "YOU" : "CLAUDE", root.clock(root.epoch(root.reading.time)), "before this agent"].join("  ·  ") : ""
                    color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1
                }
                Lnk { text: "copy"; base: cAsh; font.pixelSize: root.fs(10); onClicked: root.copyText(root.reading ? root.reading.text : "") }
                Lnk { text: "close"; base: cBone; font.pixelSize: root.fs(10); onClicked: readingDialog.close() }
            }
            ScrollView {
                Layout.fillWidth: true; Layout.fillHeight: true
                clip: true
                TextEdit {
                    width: readingDialog.availableWidth
                    readOnly: true; selectByMouse: true; wrapMode: TextEdit.Wrap
                    textFormat: TextEdit.RichText
                    text: !root.reading ? "" : root.reading.role !== "user" ? root.mdHtml(root.reading.text) : root.linkPlain(root.reading.text)
                    onLinkActivated: function(link) { root.activateLink(link) }
                    LinkCursor {}
                    color: cBone; font.family: "monospace"; font.pixelSize: root.fs(12)
                }
            }
        }
    }
    function readingOpen() { return readingDialog.visible }

    // For the harness, which cannot reach an id inside this component.
    function chatModelCount() { return chatModel.count }
    function chatModelAt(i) { return chatModel.get(i) }
    function composerText() { return composer.text }
    function nsAutoChecked() { return nsAuto.checked }
    function pollState() { return sessionPoll.interval + "/" + sessionPoll.running }

    // Polled fast only while something moves. Every poll is a synchronous
    // call to the core on the GUI thread, and Basecamp logs each: on the Duet
    // tablet (MT8183) an open session held its main thread at 75-80% of a
    // core, 12 agentEvents and 12 agentJobs calls a second (duet/duet,
    // 2026-10-15). Not gated on being visible: Basecamp 0.3.1 hosts a view in
    // a window that reports itself hidden while it is on screen, and the view's
    // own visible stays true on another tab, so 0.51.1, which went by them,
    // stopped polling altogether and never listed an agent.
    readonly property bool agentBusy: agentWorking || agentStreaming !== "" || agentSending !== ""
        || agentTranscribing || agentRecording || searchBusy || aloud !== null || speakQueue.length > 0
        || agentQueued.length > 0 || !agentCaughtUp
    Timer {
        // Finding agents: the core probes in the background and this returns
        // at once what it has. Every 3 s while some session works or waits,
        // or something changed in the last half minute; every 10 s while all
        // is quiet: each round asks every machine over the mesh, and on the
        // Duet tablet the daemon carrying it took a fifth of a core.
        interval: root.findBusy() ? 3000 : 10000
        running: root.agentsOpen && root.haveCore
        repeat: true; triggeredOnStart: true
        onTriggered: { root.refreshAgents(); interval = root.findBusy() ? 3000 : 10000 }
    }
    function findBusy() {
        if (Date.now() - lastFoundChange < 30000) return true
        return agentHosts.some(function(h) {
            return (h.sessions || []).some(function(x) { return x.state === "working" || x.state === "waiting" })
        })
    }
    Timer {
        // The open session: collected by the core, read here several times a
        // second while a reply streams, so it grows smoothly; every 1.5 s
        // while nothing moves.
        id: sessionPoll
        interval: root.coreEvents ? 3000 : root.agentBusy ? 300 : 1500
        running: root.agentsOpen && root.agentOpen !== null && root.haveCore
        repeat: true
        onTriggered: { root.pumpAgent(); root.pumpJobs(); root.pumpSearch(); root.pumpSpeech() }
    }

    // One session in the list: in its machine's group, or among the starred
    // ones, where the machine is named.
    component SessionCard: Rectangle {
        id: srow
        required property var host
        required property var sess
        property bool showHost: false
        readonly property bool up: root.hostReachable(srow.host)
        // Dimmed too while it cannot work for want of quota (QuotaTag).
        opacity: sess.limited ? 0.6 : 1

        readonly property bool isOpen: root.agentOpen !== null && root.agentOpen.address === srow.host.address && root.agentOpen.session === srow.sess.name
        height: sCol.implicitHeight + root.sz(16)
        radius: root.sz(8)
        color: isOpen ? Qt.rgba(0.21, 0.94, 0.63, 0.08) : cPanel
        border.width: 1
        border.color: srow.up && srow.sess.state === "waiting" ? cAmber : (isOpen ? cPhosphor : cLine)
        Column {
            id: sCol
            anchors.left: parent.left; anchors.right: parent.right; anchors.top: parent.top
            anchors.margins: root.sz(8)
            spacing: 3
            RowLayout {
                width: parent.width
                Text { text: srow.sess.name; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(12); elide: Text.ElideRight; Layout.fillWidth: !srow.showHost }
                CageTag { sess: srow.sess }
                QuotaTag { sess: srow.sess }
                Rectangle {
                    readonly property int n: root.unreadOf(srow.host, srow.sess)
                    visible: n > 0
                    implicitWidth: unreadText.implicitWidth + root.sz(10); implicitHeight: unreadText.implicitHeight + root.sz(2)
                    radius: height / 2; color: cBone
                    Text { id: unreadText; anchors.centerIn: parent; text: parent.n > 99 ? "99+" : String(parent.n)
                           color: cVoid; font.family: "monospace"; font.pixelSize: root.fs(9); font.bold: true }
                }
                Text { visible: srow.showHost; text: srow.host.name; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); Layout.fillWidth: true }
                Pulse { visible: srow.up && srow.sess.state !== "idle"; tint: srow.sess.state === "waiting" ? cAmber : cPhosphor }
                Text {
                    Layout.rightMargin: root.sz(22)
                    text: !srow.up ? "offline" : srow.sess.state === "waiting" ? "NEEDS YOU" : (srow.sess.state === "working" ? "WORKING" : (srow.sess.running ? "idle" : "asleep"))
                    color: !srow.up ? cAmber : srow.sess.state === "waiting" ? cAmber : (srow.sess.state === "working" ? cPhosphor : cAsh)
                    font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1
                }
            }
            Text {
                visible: (srow.sess.preview || "") !== ""
                width: parent.width
                text: srow.sess.preview || ""
                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                wrapMode: Text.Wrap; maximumLineCount: 2; elide: Text.ElideRight
            }
            // Tasks from other agents: a stalled one is the owner's to look at.
            Text {
                visible: (srow.sess.tasks_stalled || 0) > 0
                width: parent.width
                text: root.stalledLabel(srow.sess.tasks_stalled || 0)
                color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(9); elide: Text.ElideRight
            }
            Text {
                width: parent.width
                text: [root.clock(root.epoch(srow.sess.last_time)),
                       root.contextLabel(srow.sess.context_used, srow.sess.context_window),
                       root.harnessLabel(srow.sess.harness), srow.sess.cage ? root.cageWords(srow.sess.cage) : "", root.shortModel(srow.sess.model),
                       srow.sess.auto_approve && !(srow.sess.caps && !srow.sess.caps.approve) ? "auto-approve" : "",
                       root.tasksLabel(srow.sess.tasks_open || 0)].filter(function(x) { return x !== "" }).join("  ·  ")
                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9); elide: Text.ElideRight
            }
        }
        // Handlers in a list's items only schedule their work (Qt.callLater):
        // openSession calls the core, each call spins a nested event loop, and
        // a refresh of the machines in it rebuilt this very card while its
        // handler ran — Qt aborts the process on that (2026-10-04).
        MouseArea { objectName: "sessionCardArea"; anchors.fill: parent; cursorShape: Qt.PointingHandCursor; onClicked: Qt.callLater(root.openSession, srow.host, srow.sess.name) }
        // Starred: listed first. Faint until it is. Above the row's own area.
        Text {
            anchors.right: parent.right; anchors.top: parent.top; anchors.margins: root.sz(6)
            z: 2
            text: "🍄"; font.pixelSize: root.fs(13)
            opacity: srow.sess.starred ? 1 : (starMouse.containsMouse ? 0.6 : 0.25)
            MouseArea { id: starMouse; anchors.fill: parent; anchors.margins: -4; hoverEnabled: true; cursorShape: Qt.PointingHandCursor
                        onClicked: Qt.callLater(root.setStarred, srow.host, srow.sess.name, !srow.sess.starred) }
        }
    }

    // What a cage is given: its image, nix, the GitHub login, the shared
    // folder (root.cageOpts), as the machine offers them (root.cageStatus).
    // forSession: in the cage dialog, of the open session (root.agentInfo).
    component CageOptions: ColumnLayout {
        id: cageOptions
        property bool forSession: false
        // Where the open session's shared folder is on its machine: podman's
        // volumes, then the session's volume (one per set of meshes).
        readonly property string sharedHost: forSession && root.agentInfo && root.agentInfo.cage && root.agentInfo.cage.shared
            && root.cageStatus && root.cageStatus.shared_root
            ? root.cageStatus.shared_root + "/" + root.agentInfo.cage.shared + "/_data" : ""
        spacing: root.sz(6)
        Flow {
            Layout.fillWidth: true
            spacing: root.sz(8)
            Repeater {
                model: root.cageStatus && root.cageStatus.images ? root.cageStatus.images : []
                delegate: Text {
                    id: ichip
                    required property var modelData
                    required property int index
                    readonly property bool on: root.cageOpts.image === ichip.modelData || (root.cageOpts.image === "" && ichip.index === 0)
                    text: root.imageLabel(ichip.modelData)
                    color: on ? cVoid : cBone; font.family: "monospace"; font.pixelSize: root.fs(10)
                    leftPadding: root.sz(10); rightPadding: root.sz(10); topPadding: root.sz(5); bottomPadding: root.sz(5)
                    Rectangle { anchors.fill: parent; z: -1; radius: root.sz(10); color: ichip.on ? cPhosphor : "transparent"; border.color: ichip.on ? cPhosphor : cLine }
                    MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor
                                onClicked: root.cageOpts = Object.assign({}, root.cageOpts, { image: ichip.index === 0 ? "" : ichip.modelData }) }
                }
            }
        }
        // Sealed (ADR-045): for code nobody vouches for. Offered once the
        // machine has a token of its own for it; how to give it one, until then.
        CheckBox {
            id: sealBox
            objectName: "sealBox"
            enabled: !!(root.cageStatus && root.cageStatus.sealed)
            checked: root.cageOpts.sealed
            onToggled: root.cageOpts = Object.assign({}, root.cageOpts, { sealed: checked })
            text: root.cageStatus && root.cageStatus.sealed
                ? "sealed — for code you don't trust: the internet and nothing local (no LAN, no mesh, no agents), its own login, results in ~/shrooms-outbox"
                : "sealed — needs a token of its own on that machine: run `claude setup-token` there and save it to ~/.local/share/shrooms-agent/sealed-claude-token"
            contentItem: Text { leftPadding: sealBox.indicator.width + 6; text: sealBox.text; color: sealBox.enabled ? cAmber : cAsh; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10); verticalAlignment: Text.AlignVCenter }
            Layout.fillWidth: true
        }
        CheckBox {
            id: nixBox
            visible: !!(root.cageStatus && root.cageStatus.nix) && !root.cageOpts.sealed
            checked: root.cageOpts.nix
            onToggled: root.cageOpts = Object.assign({}, root.cageOpts, { nix: checked })
            text: "nix — the machine's store and profile (a single-user nix: written by the cage, as by you)"
            contentItem: Text { leftPadding: nixBox.indicator.width + 6; text: nixBox.text; color: cAsh; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10); verticalAlignment: Text.AlignVCenter }
            Layout.fillWidth: true
        }
        CheckBox {
            id: ghBox
            visible: !root.cageOpts.sealed
            checked: root.cageOpts.github
            onToggled: root.cageOpts = Object.assign({}, root.cageOpts, { github: checked })
            text: "GitHub login — your gh login, read-only"
            contentItem: Text { leftPadding: ghBox.indicator.width + 6; text: ghBox.text; color: cAsh; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10); verticalAlignment: Text.AlignVCenter }
            Layout.fillWidth: true
        }

        // The shared folder (ADR-057): asked for, like nix and the login, and
        // never for a sealed cage, which gets nothing local.
        CheckBox {
            id: sharedCheck
            objectName: "sharedCheck"
            visible: !!(root.cageStatus && root.cageStatus.shared) && !root.cageOpts.sealed
            checked: !!root.cageOpts.shared
            onToggled: root.cageOpts = Object.assign({}, root.cageOpts, { shared: checked })
            text: "shared folder — " + (root.cageStatus && root.cageStatus.shared_in ? root.cageStatus.shared_in : "/shared")
                + ", read-write, the same folder as the other caged sessions on that machine that have it and are on the same meshes"
            contentItem: Text { leftPadding: sharedCheck.indicator.width + 6; text: sharedCheck.text; color: cAsh; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10); verticalAlignment: Text.AlignVCenter }
            Layout.fillWidth: true
        }
        // Where the open session's shared folder is, to copy or open. The path
        // is a TextEdit with selectByMouse, so it can be copied, and the open
        // action is a SEPARATE link: a MouseArea child of the TextEdit swallows
        // the press and makes the path unselectable.
        Rectangle {
            objectName: "sharedBox"
            visible: cageOptions.sharedHost !== "" && !!root.cageOpts.shared && !root.cageOpts.sealed
            Layout.fillWidth: true
            implicitHeight: sharedCol.implicitHeight + root.sz(16)
            radius: root.sz(6)
            color: "transparent"
            border.color: cLine
            ColumnLayout {
                id: sharedCol
                anchors.fill: parent
                anchors.margins: root.sz(8)
                spacing: root.sz(5)
                Text {
                    text: "SHARED FOLDER, ON THAT MACHINE"
                    color: cPhosphor
                    font.family: "monospace"; font.pixelSize: root.fs(10)
                }
                RowLayout {
                    Layout.fillWidth: true
                    spacing: root.sz(8)
                    TextEdit {
                        objectName: "sharedHostPath"
                        // A maximum, not fillWidth: OPEN then sits beside the
                        // path, not at the far edge of the box.
                        Layout.maximumWidth: sharedCol.width * 0.65
                        text: cageOptions.sharedHost
                        readOnly: true; selectByMouse: true
                        wrapMode: TextEdit.WrapAtWordBoundaryOrAnywhere
                        color: cBone; font.family: "monospace"; font.pixelSize: root.fs(10)
                    }
                    Lnk {
                        objectName: "sharedOpen"
                        text: "OPEN"
                        onClicked: Qt.openUrlExternally("file://" + cageOptions.sharedHost)
                    }
                }
            }
        }
    }

    // A hand over a link in text: TextEdit shows none of its own. Hover only
    // (no buttons), so clicks still reach the text — links and selection.
    component LinkCursor: MouseArea {
        anchors.fill: parent
        acceptedButtons: Qt.NoButton
        hoverEnabled: true
        cursorShape: parent.linkAt(mouseX, mouseY) !== "" ? Qt.PointingHandCursor : Qt.IBeamCursor
    }

    // A setting's state, outlined in its colour (the CAGED card's style).
    component StateBadge: Text {
        id: sbadge
        signal clicked()
        property color tint: cBone
        color: tint
        font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1
        leftPadding: root.sz(6); rightPadding: root.sz(6); topPadding: root.sz(2); bottomPadding: root.sz(2)
        Rectangle { anchors.fill: parent; z: -1; radius: root.sz(4); color: "transparent"; border.color: sbadge.tint }
        MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor; onClicked: sbadge.clicked() }
    }
    // A row of the settings: what it is and what it is now. A switch flips
    // when clicked; any other row opens its editor under it.
    component SettingRow: RowLayout {
        id: srow2
        signal activate()
        property string label: ""
        property string value: ""
        property string name: ""
        property string key: ""
        property bool toggle: false
        property color tint: cBone
        Layout.fillWidth: true
        spacing: root.sz(12)
        Text { text: srow2.label; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11); Layout.preferredWidth: root.sz(230) }
        Lnk { objectName: srow2.name; base: srow2.tint; font.pixelSize: root.fs(11)
              text: srow2.value + (srow2.toggle ? "  ⇄" : srow2.key !== "" && settingsDialog.row === srow2.key ? "  ⌄" : "  ›")
              Layout.fillWidth: true; elide: Text.ElideRight; onClicked: srow2.activate() }
    }
    // A row's editor, under it, outlined; shown while it is the open row.
    component SettingEditor: Rectangle {
        id: sed
        property string row: ""
        default property alias content: sedCol.data
        visible: settingsDialog.row === row
        Layout.fillWidth: true
        Layout.bottomMargin: root.sz(8)
        implicitHeight: sedCol.implicitHeight + root.sz(28)
        color: "transparent"; border.color: cLine; radius: root.sz(6)
        ColumnLayout { id: sedCol; anchors.fill: parent; anchors.margins: root.sz(14); spacing: root.sz(10) }
    }
    // Who may send it files, who asked, and what came: in its dialog (the
    // header's "files") and under its row in the settings.
    component FilesEditor: ColumnLayout {
        spacing: root.sz(8)
        // Who asked and was refused: allow, or set it aside.
        Text { visible: !!(root.agentInfo && root.agentInfo.file_requests && root.agentInfo.file_requests.length)
               text: "WANTS TO SEND FILES"; color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
        Repeater {
            model: root.agentInfo && root.agentInfo.file_requests ? root.agentInfo.file_requests : []
            delegate: RowLayout {
                required property var modelData
                Layout.fillWidth: true
                Text { Layout.fillWidth: true; elide: Text.ElideRight; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11)
                       text: modelData.from + (modelData.name ? "  tried " + modelData.name : "") }
                Lnk { text: "allow"; base: cPhosphor; font.pixelSize: root.fs(10)
                      onClicked: Qt.callLater(root.setAcceptFiles, root.filesAllow(root.agentInfo.accept_files_from, modelData.from)) }
                Lnk { text: "ignore"; base: cAsh; font.pixelSize: root.fs(10)
                      onClicked: Qt.callLater(root.ignoreFileRequest, modelData.from) }
            }
        }
        // Who it takes files from: nobody until allowed.
        Text { text: "TAKES FILES FROM"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); Layout.topMargin: root.sz(8) }
        Text { visible: !(root.agentInfo && root.agentInfo.accept_files_from && root.agentInfo.accept_files_from.length)
               text: "nobody yet"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11) }
        Repeater {
            model: root.agentInfo && root.agentInfo.accept_files_from ? root.agentInfo.accept_files_from : []
            delegate: RowLayout {
                required property var modelData
                Layout.fillWidth: true
                Text { Layout.fillWidth: true; text: modelData; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                Lnk { text: "×"; base: cRust; font.pixelSize: root.fs(12)
                      onClicked: Qt.callLater(root.setAcceptFiles, root.filesDeny(root.agentInfo.accept_files_from, modelData)) }
            }
        }
        RowLayout {
            Layout.fillWidth: true
            TextField {
                id: filesAdd
                Layout.fillWidth: true
                placeholderText: "machine/session, or machine/ and a star for all of it"
                color: cBone; placeholderTextColor: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                background: Rectangle { color: cVoid; radius: 6; border.color: filesAdd.activeFocus ? cPhosphor : cLine }
                onAccepted: addFiles.clicked()
            }
            Lnk { id: addFiles; text: "ADD"; base: root.filesValid(filesAdd.text) ? cPhosphor : cAsh; font.pixelSize: root.fs(10)
                  onClicked: if (root.filesValid(filesAdd.text) && root.setAcceptFiles(root.filesAllow(root.agentInfo ? root.agentInfo.accept_files_from : [], filesAdd.text))) filesAdd.text = "" }
        }
        // A sealed session sends nothing itself: its outbox is carried out by its
        // machine's agent, to a task's asker when the task ends, or here by hand.
        Text { visible: !!(root.agentInfo && root.agentInfo.cage && root.agentInfo.cage.sealed)
               text: "OUTBOX — sent to a task's asker when the task ends; to send it all elsewhere:"
               Layout.fillWidth: true; wrapMode: Text.Wrap
               color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); Layout.topMargin: root.sz(8) }
        RowLayout {
            visible: !!(root.agentInfo && root.agentInfo.cage && root.agentInfo.cage.sealed)
            Layout.fillWidth: true
            TextField {
                id: outboxTo
                Layout.fillWidth: true
                placeholderText: "machine/session"
                color: cBone; placeholderTextColor: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                background: Rectangle { color: cVoid; radius: 6; border.color: outboxTo.activeFocus ? cPhosphor : cLine }
            }
            Lnk { text: "SEND"; base: root.filesValid(outboxTo.text) ? cPhosphor : cAsh; font.pixelSize: root.fs(10)
                  onClicked: if (root.sendOutbox(outboxTo.text)) outboxTo.text = "" }
        }
        // What other agents sent it.
        Text { text: "RECEIVED"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); Layout.topMargin: root.sz(8) }
        Text { visible: root.droppedFiles.length === 0; text: "nothing yet"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11) }
        Repeater {
            model: root.droppedFiles
            delegate: RowLayout {
                required property var modelData
                Layout.fillWidth: true
                ColumnLayout {
                    Layout.fillWidth: true
                    spacing: 0
                    Text { Layout.fillWidth: true; elide: Text.ElideMiddle; text: modelData.name; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                    Text { Layout.fillWidth: true; elide: Text.ElideRight; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9)
                           text: "from " + modelData.from + " · " + root.sizeLabel(modelData.size) + " · " + modelData.path }
                }
                Lnk { text: "delete"; base: cRust; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.removeDropped, modelData) }
            }
        }
    
    }
    // Tasks from caged agents (ADR-044, ADR-070): in its dialog (the request
    // line's "review") and under its row in the settings.
    component CagedEditor: ColumnLayout {
        spacing: root.sz(8)
        // Tasks held from cages it does not take tasks from yet (ADR-070).
        Text { visible: root.cagedAsks(root.agentInfo).length > 0
               text: "WANTS TO GIVE IT A TASK"; color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
        Repeater {
            model: root.cagedAsks(root.agentInfo)
            delegate: RowLayout {
                required property var modelData
                Layout.fillWidth: true
                Text { Layout.fillWidth: true; elide: Text.ElideRight; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11)
                       text: modelData.from + "  " + modelData.titles.join(" · ") }
                Lnk { text: "allow"; base: cPhosphor; font.pixelSize: root.fs(10)
                      onClicked: Qt.callLater(root.setAcceptCagedFrom, root.filesAllow(root.agentInfo.accept_caged_from, modelData.from)) }
                Lnk { text: "decline"; base: cRust; font.pixelSize: root.fs(10)
                      onClicked: Qt.callLater(root.declineTasksFrom, modelData.from) }
            }
        }
        RowLayout {
            Layout.fillWidth: true
            Layout.topMargin: root.sz(8)
            readonly property bool on: !!(root.agentInfo && root.agentInfo.accept_caged)
            Text { Layout.fillWidth: true; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10)
                   color: parent.on ? cViolet : cAsh
                   text: parent.on ? "FROM EVERY CAGED AGENT — on: any cage on the mesh may give it tasks"
                                   : "FROM EVERY CAGED AGENT — off: only those below" }
            Lnk { text: parent.on ? "turn off" : "turn on"; base: parent.on ? cRust : cViolet; font.pixelSize: root.fs(10)
                  onClicked: Qt.callLater(root.setAcceptCaged, !parent.on) }
        }
        Text { text: "TAKES TASKS FROM"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); Layout.topMargin: root.sz(8) }
        Text { visible: !(root.agentInfo && root.agentInfo.accept_caged_from && root.agentInfo.accept_caged_from.length)
               text: "no cage by name"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11) }
        Repeater {
            model: root.agentInfo && root.agentInfo.accept_caged_from ? root.agentInfo.accept_caged_from : []
            delegate: RowLayout {
                required property var modelData
                Layout.fillWidth: true
                Text { Layout.fillWidth: true; text: modelData; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                Lnk { text: "×"; base: cRust; font.pixelSize: root.fs(12)
                      onClicked: Qt.callLater(root.setAcceptCagedFrom, root.filesDeny(root.agentInfo.accept_caged_from, modelData)) }
            }
        }
        RowLayout {
            Layout.fillWidth: true
            TextField {
                id: cagedAdd
                Layout.fillWidth: true
                placeholderText: "machine/session, or machine/ and a star for all of it"
                color: cBone; placeholderTextColor: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                background: Rectangle { color: cVoid; radius: 6; border.color: cagedAdd.activeFocus ? cPhosphor : cLine }
                onAccepted: addCaged.clicked()
            }
            Lnk { id: addCaged; text: "ADD"; base: root.filesValid(cagedAdd.text) ? cPhosphor : cAsh; font.pixelSize: root.fs(10)
                  onClicked: if (root.filesValid(cagedAdd.text) && root.setAcceptCagedFrom(root.filesAllow(root.agentInfo ? root.agentInfo.accept_caged_from : [], cagedAdd.text))) cagedAdd.text = "" }
        }
    
    }
    component SettingsHead: Text {
        Layout.topMargin: root.sz(10)
        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1.5
    }

    component Lnk: Text {
        id: lnk
        signal clicked()
        property color base: cPhosphor
        // A hint on hover, through the one shared hint (an attached ToolTip
        // can outlive its row and crash Basecamp).
        property string tip: ""
        Component.onDestruction: if (tip !== "") root.showHint(lnk, "")
        color: lnkMouse.containsMouse ? cBone : base
        font.family: "monospace"; font.pixelSize: root.fs(11)
        font.underline: lnkMouse.containsMouse
        MouseArea { id: lnkMouse; anchors.fill: parent; hoverEnabled: true; cursorShape: Qt.PointingHandCursor; onClicked: lnk.clicked()
                    onContainsMouseChanged: if (lnk.tip !== "") root.showHint(lnk, containsMouse ? lnk.tip : "") }
    }

    // One session on the board: its name, machine and state, its last lines
    // (the agent's ?tail), and its figures. Clicked, it fills the panel.
    component BoardCard: Rectangle {
        id: bcard
        required property var card
        readonly property string cardKey: card.key
        readonly property var host: card.host
        readonly property var sess: card.sess
        readonly property bool up: root.hostReachable(bcard.host)
        readonly property int tailLines: 6
        // Dimmed too while it cannot work for want of quota (QuotaTag).
        opacity: sess.limited ? 0.6 : 1
        height: bCol.implicitHeight + root.sz(16)
        radius: root.sz(8)
        color: cPanel
        border.width: 1
        border.color: !bcard.up ? cLine : bcard.sess.state === "waiting" ? cAmber : bcard.sess.state === "working" ? Qt.rgba(0.21, 0.94, 0.63, 0.5) : cLine
        Column {
            id: bCol
            anchors.left: parent.left; anchors.right: parent.right; anchors.top: parent.top
            anchors.margins: root.sz(8)
            spacing: 3
            // What this session OWES and what it is WAITING FOR. A card doing four
            // things should say so rather than looking idle.
            Text {
                width: parent.width; elide: Text.ElideRight
                visible: text !== ""
                text: root.loadLabel(root.cardLoadData[bcard.cardKey])
                color: root.cardNeedsYou(bcard.cardKey) ? cAmber : cAsh
                font.family: "monospace"; font.pixelSize: root.fs(9)
            }
            RowLayout {
                width: parent.width
                spacing: 6
                Text { text: (bcard.sess.starred ? "🍄 " : "") + bcard.sess.name; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(13); elide: Text.ElideRight; Layout.maximumWidth: bcard.width * 0.5 }
                CageTag { sess: bcard.sess }
                QuotaTag { sess: bcard.sess }
                Rectangle {
                    readonly property int n: root.unreadOf(bcard.host, bcard.sess)
                    visible: n > 0
                    implicitWidth: bUnread.implicitWidth + root.sz(10); implicitHeight: bUnread.implicitHeight + root.sz(2)
                    radius: height / 2; color: cBone
                    Text { id: bUnread; anchors.centerIn: parent; text: parent.n > 99 ? "99+" : String(parent.n)
                           color: cVoid; font.family: "monospace"; font.pixelSize: root.fs(9); font.bold: true }
                }
                Text { text: bcard.host.name; color: root.meshTint(bcard.host.mesh); font.family: "monospace"; font.pixelSize: root.fs(10); elide: Text.ElideRight; Layout.fillWidth: true }
                Pulse { visible: bcard.up && bcard.sess.state !== "idle"; tint: bcard.sess.state === "waiting" ? cAmber : cPhosphor }
                Text {
                    text: !bcard.up ? "offline" : bcard.sess.state === "waiting" ? "NEEDS YOU" : (bcard.sess.state === "working" ? "WORKING" : (bcard.sess.running ? "idle" : "asleep"))
                    color: !bcard.up ? cAmber : bcard.sess.state === "waiting" ? cAmber : (bcard.sess.state === "working" ? cPhosphor : cAsh)
                    font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1
                }
            }
            // The last lines, a fixed number of rows so the cards line up;
            // an agent from before ?tail shows the preview instead.
            Column {
                width: parent.width
                height: bcard.tailLines * (root.fs(10) + root.sz(5))
                clip: true
                Repeater {
                    model: (bcard.sess.tail && bcard.sess.tail.length > 0) ? bcard.sess.tail.slice(-bcard.tailLines)
                                                                          : [bcard.sess.preview || ""]
                    delegate: Text {
                        required property var modelData
                        width: parent.width
                        text: String(modelData)
                        color: /^›/.test(text) ? cBone : /^▸/.test(text) ? cAsh : /^◆/.test(text) ? cViolet : Qt.rgba(0.84, 0.87, 0.89, 0.8)
                        font.family: "monospace"; font.pixelSize: root.fs(10)
                        elide: Text.ElideRight; maximumLineCount: 1
                        height: root.fs(10) + root.sz(5)
                    }
                }
            }
            Text {
                visible: (bcard.sess.tasks_stalled || 0) > 0
                width: parent.width
                text: root.stalledLabel(bcard.sess.tasks_stalled || 0)
                color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(9); elide: Text.ElideRight
            }
            Text {
                width: parent.width
                text: [root.clock(root.epoch(bcard.sess.last_time)),
                       root.contextLabel(bcard.sess.context_used, bcard.sess.context_window),
                       root.harnessLabel(bcard.sess.harness), bcard.sess.cage ? root.cageWords(bcard.sess.cage) : "", root.shortModel(bcard.sess.model),
                       root.tasksLabel(bcard.sess.tasks_open || 0)].filter(function(x) { return x !== "" }).join("  ·  ")
                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9); elide: Text.ElideRight
            }
        }
        // As the list's cards: the handler only schedules (Qt.callLater).
        MouseArea { objectName: "boardCardArea"; anchors.fill: parent; cursorShape: Qt.PointingHandCursor; onClicked: Qt.callLater(root.openSession, bcard.host, bcard.sess.name) }
    }

    // The board: the cards in a grid that fills the panel, and over them the
    // tasks between agents, a dashed curve from the asker to the worker,
    // coloured by how the task stands; one being worked on moves.
    // The owner's goals (ADR-096): what they asked, how far each has got,
    // and what in it waits on them. In sections by what each asks of the
    // owner, after a review by bosgame-ab27/ui-ux (2026-12-17): the one state
    // the owner had to act on was sky, uncounted, its buttons like "more".
    component GoalPill: Text {
        id: gpill
        signal clicked()
        property color tint: cAsh
        color: gpillMouse.containsMouse ? cVoid : tint
        font.family: "monospace"; font.pixelSize: root.fs(10)
        leftPadding: root.sz(10); rightPadding: root.sz(10); topPadding: root.sz(4); bottomPadding: root.sz(4)
        Rectangle { anchors.fill: parent; z: -1; radius: root.sz(10); color: gpillMouse.containsMouse ? gpill.tint : "transparent"; border.color: gpill.tint }
        MouseArea { id: gpillMouse; anchors.fill: parent; hoverEnabled: true; cursorShape: Qt.PointingHandCursor; onClicked: gpill.clicked() }
    }
    component GoalSectionHead: Text {
        Layout.topMargin: root.sz(8)
        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1.5
    }
    component GoalCard: Rectangle {
        id: gcard
        required property var modelData
        readonly property var g: modelData.goal
        readonly property bool opened: root.goalOpen === g.id
        readonly property bool asks: root.goalAsks(modelData)
        readonly property var last: root.goalLastLine(g)
        Layout.fillWidth: true
        Layout.maximumWidth: root.sz(900)
        implicitHeight: gcol.implicitHeight + root.sz(20)
        color: cardMouse.containsMouse && !opened ? Qt.lighter(cPanel, 1.25) : cPanel
        radius: root.sz(8)
        border.color: asks ? cAmber : opened ? cPhosphor : cLine
        opacity: g.state === "done" && !opened ? 0.65 : 1
        // The whole card opens it; its pills and links sit above this.
        MouseArea { id: cardMouse; anchors.fill: parent; hoverEnabled: true; cursorShape: Qt.PointingHandCursor
                    onClicked: root.goalOpen = gcard.opened ? "" : gcard.g.id }
        ColumnLayout {
            id: gcol
            anchors { left: parent.left; right: parent.right; top: parent.top; margins: root.sz(10) }
            spacing: root.sz(5)
            RowLayout {
                Layout.fillWidth: true
                spacing: root.sz(8)
                Text { text: "◆"; color: root.goalTint(gcard.modelData); font.pixelSize: root.fs(12) }
                Text { Layout.fillWidth: true; text: gcard.g.title; color: cBone; elide: Text.ElideRight
                       font.family: "monospace"; font.pixelSize: root.fs(13); font.bold: true }
                Text { text: root.goalStateWord(gcard.g.state); color: root.goalTint(gcard.modelData); font.family: "monospace"; font.pixelSize: root.fs(10) }
            }
            // Who leads it, where, and how big and old it is.
            Text {
                Layout.fillWidth: true
                text: gcard.g.session + " @" + gcard.modelData.host.name + "  ·  " +
                      (root.goalTasks(gcard.g.id).length === 1 ? "1 task" : root.goalTasks(gcard.g.id).length + " tasks") + "  ·  " +
                      root.planAge(Date.parse(gcard.g.created)).replace(" ago", "")
                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); elide: Text.ElideRight
            }
            // What it asks of the owner, said once.
            Text {
                Layout.fillWidth: true; Layout.maximumWidth: root.sz(680)
                visible: gcard.g.state === "proposed-done" && (gcard.g.summary || "") !== ""
                text: "<font color='" + cAsh + "'>result </font>" + root.escapeHtml(gcard.g.summary || "")
                textFormat: Text.StyledText; color: cBone; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(11)
                maximumLineCount: gcard.opened ? 40 : 3; elide: Text.ElideRight
            }
            Text {
                Layout.fillWidth: true; Layout.maximumWidth: root.sz(680)
                visible: gcard.g.state === "proposed" && (gcard.g.why || "") !== ""
                text: "<font color='" + cAsh + "'>why </font>" + root.escapeHtml(gcard.g.why || "")
                textFormat: Text.StyledText; color: cBone; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(11)
            }
            Text {
                Layout.fillWidth: true; Layout.maximumWidth: root.sz(680)
                visible: !gcard.opened && gcard.g.state !== "proposed-done" && gcard.last !== null
                text: gcard.last ? gcard.last.text : ""
                color: cBone; opacity: 0.85; wrapMode: Text.Wrap; maximumLineCount: 2; elide: Text.ElideRight
                font.family: "monospace"; font.pixelSize: root.fs(11)
            }
            // Under it, what waits on the owner: each with the one thing to do.
            Repeater {
                model: gcard.g.state !== "done" ? gcard.modelData.waiting : []
                delegate: RowLayout {
                    required property var modelData
                    Layout.fillWidth: true
                    spacing: root.sz(8)
                    Text { text: "●"; color: cAmber; font.pixelSize: root.fs(10) }
                    Text { Layout.fillWidth: true; text: modelData.text; color: cBone; elide: Text.ElideRight; font.family: "monospace"; font.pixelSize: root.fs(10) }
                    Lnk { text: modelData.what; base: cAmber; font.pixelSize: root.fs(10); onClicked: root.openGoalSession(modelData) }
                }
            }
            // Navigation left, as links; the decision right, as pills.
            RowLayout {
                Layout.fillWidth: true
                Layout.topMargin: root.sz(2)
                spacing: root.sz(12)
                Lnk { text: "open " + gcard.g.session; base: cAsh; font.pixelSize: root.fs(10)
                      onClicked: root.openGoalSession({ host: gcard.modelData.host, session: gcard.g.session }) }
                Lnk { text: gcard.opened ? "less" : "more"; base: cAsh; font.pixelSize: root.fs(10); onClicked: root.goalOpen = gcard.opened ? "" : gcard.g.id }
                Item { Layout.fillWidth: true }
                GoalPill { visible: gcard.g.state === "proposed-done"; text: "✓ confirm done"; tint: cPhosphor; onClicked: root.setGoalState(gcard.modelData, "done") }
                GoalPill { visible: gcard.g.state === "proposed-done"; text: "not yet"; onClicked: root.setGoalState(gcard.modelData, "working") }
                GoalPill { visible: gcard.g.state === "proposed"; text: "take it on"; tint: cPhosphor; onClicked: root.setGoalState(gcard.modelData, "working") }
                GoalPill { visible: gcard.g.state === "proposed"; text: "decline"; onClicked: root.setGoalState(gcard.modelData, "done", "declined") }
            }
            // Opened: the tasks as aligned rows, then the updates, then the
            // acts that are rarely wanted.
            GoalSectionHead { visible: gcard.opened && (gcard.g.brief || "") !== ""; text: "ASKED" }
            Text { visible: gcard.opened && (gcard.g.brief || "") !== ""; Layout.fillWidth: true; Layout.maximumWidth: root.sz(680)
                   text: gcard.g.brief || ""; color: cBone; opacity: 0.85; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10) }
            GoalSectionHead { visible: gcard.opened; text: "TASKS" }
            Text { visible: gcard.opened && root.goalTree(gcard.g.id).length === 0; text: "no tasks yet"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
            Repeater {
                model: gcard.opened ? root.goalTree(gcard.g.id) : []
                delegate: RowLayout {
                    required property var modelData
                    readonly property var md: modelData.task.metadata || {}
                    readonly property string word: root.taskStateWord(modelData.task)
                    Layout.fillWidth: true; Layout.maximumWidth: root.sz(780)
                    Layout.leftMargin: root.sz(16) * modelData.depth
                    spacing: root.sz(8)
                    Text { text: "●"; color: root.taskDot(parent.word); font.pixelSize: root.fs(9) }
                    Text { Layout.fillWidth: true; text: md["shrooms/title"] || String((modelData.task.history && modelData.task.history[0] && modelData.task.history[0].parts && modelData.task.history[0].parts[0].text) || "a task").split("\n")[0]
                           color: cBone; elide: Text.ElideRight; font.family: "monospace"; font.pixelSize: root.fs(10) }
                    Text { text: (md["shrooms/session"] || "") + " @" + modelData.host.name; color: root.meshTint(modelData.host.mesh || ""); font.family: "monospace"; font.pixelSize: root.fs(9) }
                    Text { text: parent.word; color: root.taskDot(parent.word); font.family: "monospace"; font.pixelSize: root.fs(9); Layout.preferredWidth: root.sz(80); horizontalAlignment: Text.AlignRight }
                }
            }
            GoalSectionHead { visible: gcard.opened; text: "UPDATES" }
            Text { visible: gcard.opened && root.goalUpdates(gcard.g).length === 0; text: "no updates yet"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
            Repeater {
                model: gcard.opened ? root.goalUpdates(gcard.g) : []
                delegate: RowLayout {
                    required property var modelData
                    Layout.fillWidth: true; Layout.maximumWidth: root.sz(780)
                    spacing: root.sz(10)
                    Text { text: root.planAge(Date.parse(modelData.at)).replace(" ago", ""); color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9); Layout.preferredWidth: root.sz(56); Layout.alignment: Qt.AlignTop }
                    Text { Layout.fillWidth: true; text: modelData.text; color: cBone; opacity: 0.9; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10) }
                }
            }
            Row {
                visible: gcard.opened
                spacing: root.sz(14)
                topPadding: root.sz(4)
                Lnk { visible: gcard.g.state === "working"; text: "close without finishing"; base: cAsh; font.pixelSize: root.fs(10); onClicked: root.setGoalState(gcard.modelData, "done") }
                Lnk { visible: gcard.g.state === "done"; text: "reopen"; base: cAsh; font.pixelSize: root.fs(10); onClicked: root.setGoalState(gcard.modelData, "working") }
                Lnk { visible: gcard.g.state === "done"; text: gcard.g.archived ? "unarchive" : "archive"; base: cAsh; font.pixelSize: root.fs(10)
                      onClicked: root.archiveGoal(gcard.modelData, !gcard.g.archived) }
            }
        }
    }
    // Every machine's routines by when they run next (ADR-099).
    component RoutinesView: ColumnLayout {
        spacing: root.sz(10)
        RowLayout {
            spacing: 8
            Pulse {}
            Text { text: "AGENTS · ROUTINES"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
            Item { Layout.fillWidth: true }
            Lnk { text: "goals"; base: cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.showGoals) }
            Lnk { text: "board"; base: cAsh; font.pixelSize: root.fs(10); onClicked: { root.hideRoutines(); Qt.callLater(root.showBoard) } }
            Lnk { objectName: "routinesToList"; text: "sessions"; base: cAsh; font.pixelSize: root.fs(10); onClicked: root.hideRoutines() }
        }
        Item {
            Layout.fillWidth: true
            Layout.fillHeight: true
            visible: root.routinesAll.length === 0
            ColumnLayout {
                anchors.centerIn: parent
                width: Math.min(parent.width - root.sz(40), root.sz(560))
                spacing: root.sz(10)
                Text { text: "⏱ no routines yet"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(13) }
                Text { Layout.fillWidth: true; wrapMode: Text.Wrap; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11)
                       text: "Open a session, then settings → routines → add: when it runs, an optional check (a command run first, without the model) and a prompt. Or ask the session to set one up." }
                Text { Layout.fillWidth: true; wrapMode: Text.Wrap; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                       text: "An example that looks after GitHub pull requests and issues is in the shrooms repository, examples/routines/github." }
            }
        }
        ScrollView {
            id: routinesScroll
            visible: root.routinesAll.length > 0
            Layout.fillWidth: true
            Layout.fillHeight: true
            clip: true
            contentWidth: availableWidth
            ColumnLayout {
                width: routinesScroll.availableWidth
                spacing: root.sz(8)
                Repeater {
                    model: root.routinesAll
                    delegate: Rectangle {
                        id: rcard
                        required property var modelData
                        Layout.fillWidth: true
                        implicitHeight: rcol.implicitHeight + root.sz(20)
                        radius: root.sz(8)
                        color: rcMouse.containsMouse ? Qt.lighter(cPanel, 1.15) : cPanel
                        border.color: rcard.modelData.paused ? cAmber : cLine
                        ColumnLayout {
                            id: rcol
                            anchors.fill: parent
                            anchors.margins: root.sz(10)
                            spacing: 2
                            RowLayout {
                                Layout.fillWidth: true
                                Text { text: "⏱ " + rcard.modelData.routine.title; color: root.routineOn(rcard.modelData.routine) ? cBone : cAsh
                                       font.family: "monospace"; font.pixelSize: root.fs(12); Layout.fillWidth: true; elide: Text.ElideRight }
                                Text { text: rcard.modelData.session + " · " + rcard.modelData.host.name; color: cSky
                                       font.family: "monospace"; font.pixelSize: root.fs(10) }
                            }
                            Text { text: root.routineWhen(rcard.modelData.routine) + " · " + root.routineNext(rcard.modelData.routine)
                                   color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            Text { text: "last: " + root.routineLast(rcard.modelData.routine); Layout.fillWidth: true; elide: Text.ElideRight
                                   color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            Text { visible: !!rcard.modelData.paused || !!rcard.modelData.routine.checks_off; Layout.fillWidth: true; wrapMode: Text.Wrap
                                   text: rcard.modelData.paused ? "not run: " + rcard.modelData.paused : "its check does not run until you save it"
                                   color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
                        }
                        MouseArea { id: rcMouse; anchors.fill: parent; hoverEnabled: true; cursorShape: Qt.PointingHandCursor
                                    onClicked: Qt.callLater(root.openRoutine, rcard.modelData) }
                    }
                }
            }
        }
    }
    component GoalsView: ColumnLayout {
        spacing: root.sz(10)
        RowLayout {
            spacing: 8
            Pulse {}
            Text { text: "AGENTS · GOALS"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
            Text { visible: root.goalsWaiting > 0; text: root.goalsWaiting + " waiting on you"; color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
            Item { Layout.fillWidth: true }
            Lnk { visible: root.goalsArchived > 0 || root.goalsShowArchived
                  text: root.goalsShowArchived ? "← current" : "archived (" + root.goalsArchived + ")"; base: cAsh; font.pixelSize: root.fs(10)
                  onClicked: { root.goalsShowArchived = !root.goalsShowArchived; root.goalOpen = "" } }
            Lnk { text: "routines"; base: cAsh; font.pixelSize: root.fs(10); onClicked: { root.hideGoals(); Qt.callLater(root.showRoutines) } }
            Lnk { objectName: "goalsToBoard"; text: "board"; base: cAsh; font.pixelSize: root.fs(10); onClicked: { root.hideGoals(); Qt.callLater(root.showBoard) } }
            Lnk { objectName: "goalsToList"; text: "sessions"; base: cAsh; font.pixelSize: root.fs(10); onClicked: root.hideGoals() }
        }
        // Nothing yet: how to start, in three steps, in the middle.
        Item {
            Layout.fillWidth: true
            Layout.fillHeight: true
            visible: root.goalRowList.length === 0
            ColumnLayout {
                anchors.centerIn: parent
                width: Math.min(parent.width - root.sz(40), root.sz(560))
                spacing: root.sz(10)
                Text { text: root.goalsShowArchived ? "◆ no archived goals" : "◆ no goals yet"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(13) }
                Repeater {
                    model: root.goalsShowArchived ? [] : [
                        "1  In a session, write what you want done.",
                        "2  Press AS GOAL instead of SEND, or start the message (typed or spoken) with \"Goal:\".",
                        "3  Follow it here: the tasks it leads to, the updates the agents post, and what waits on you."]
                    delegate: Text { required property var modelData; Layout.fillWidth: true; text: modelData; wrapMode: Text.Wrap
                                     color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                }
                Text { visible: !root.goalsShowArchived; Layout.fillWidth: true; wrapMode: Text.Wrap
                       text: "Agents may also propose goals; they show here for you to take on or decline."
                       color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
            }
        }
        ScrollView {
            id: goalsScroll
            visible: root.goalRowList.length > 0
            Layout.fillWidth: true
            Layout.fillHeight: true
            clip: true
            contentWidth: availableWidth
            ColumnLayout {
                width: goalsScroll.availableWidth
                spacing: root.sz(8)
                GoalSectionHead { visible: root.goalSection("asks").length > 0; text: "WAITING ON YOU" }
                Repeater { model: root.goalSection("asks"); delegate: GoalCard {} }
                GoalSectionHead { visible: root.goalSection("working").length > 0; text: "IN PROGRESS" }
                Repeater { model: root.goalSection("working"); delegate: GoalCard {} }
                RowLayout {
                    visible: root.goalSection("done").length > 0
                    spacing: root.sz(10)
                    GoalSectionHead { text: "DONE · " + root.goalSection("done").length }
                    Lnk { Layout.topMargin: root.sz(8); text: root.goalsDoneOpen ? "hide" : "show"; base: cAsh; font.pixelSize: root.fs(9)
                          onClicked: root.goalsDoneOpen = !root.goalsDoneOpen }
                }
                Repeater { model: root.goalsDoneOpen || root.goalsShowArchived ? root.goalSection("done") : []; delegate: GoalCard {} }
            }
        }
    }

    component BoardView: ColumnLayout {
        id: board
        spacing: root.sz(10)
        RowLayout {
            spacing: 8
            Pulse {}
            Text { text: "AGENTS · BOARD"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
            Item { Layout.fillWidth: true }
            Row {
                spacing: root.sz(10)
                visible: root.boardEdgeList.length > 0
                Repeater {
                    model: [["working", "working"], ["input-required", "blocked"], ["stalled", "stalled"], ["submitted", "queued"]]
                    delegate: Text {
                        required property var modelData
                        text: "╌ " + modelData[1]; color: root.edgeTint(modelData[0])
                        font.family: "monospace"; font.pixelSize: root.fs(9)
                    }
                }
            }
            Lnk { visible: root.haveCore; text: root.usageGlance ? "usage " + root.usageGlance.percent + "%" : "usage"
                  base: !root.usageGlance ? cAsh : root.usageGlance.level === 2 ? cRust : root.usageGlance.level === 1 ? cAmber : cAsh
                  font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.openUsage) }
            Lnk { visible: root.haveCore; text: "voice"; base: cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.openVoice) }
            Lnk { visible: root.haveCore; text: root.goalsWaiting > 0 ? "goals · " + root.goalsWaiting : "goals"
                  base: root.goalsWaiting > 0 ? cAmber : cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.showGoals) }
            Lnk { visible: root.haveCore; text: "routines"; base: cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.showRoutines) }
            Lnk { objectName: "toList"; text: "list"; base: cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.setBoard, false) }
        }
        Text {
            Layout.fillWidth: true
            visible: root.agentHosts.length === 0
            wrapMode: Text.Wrap
            text: root.haveCore ? "Looking for agents among the reachable peers…" : "Agents need shrooms_agents_core, which runs inside Basecamp."
            color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
        }
        RowLayout {
            Layout.fillWidth: true
            Layout.fillHeight: true
            spacing: root.sz(10)
        ScrollView {
            id: boardScroll
            Layout.fillWidth: true
            Layout.fillHeight: true
            clip: true
            contentWidth: availableWidth
            Item {
                width: boardScroll.availableWidth
                // Room above the first row for a link that arcs over it.
                implicitHeight: boardFlow.y + boardFlow.height + root.sz(8)
                height: implicitHeight
                Flow {
                    id: boardFlow
                    objectName: "boardFlow"
                    y: root.sz(40)
                    width: parent.width
                    readonly property real gap: root.sz(28)
                    readonly property int cols: Math.max(1, Math.floor((width + gap) / (root.sz(380) + gap)))
                    readonly property real cardW: Math.floor((width - gap * (cols - 1)) / cols)
                    spacing: gap
                    onPositioningComplete: links.requestPaint()
                    Repeater {
                        model: root.boardCardList
                        delegate: BoardCard {
                            required property var modelData
                            card: modelData
                            width: boardFlow.cardW
                        }
                    }
                }
                Canvas {
                    id: links
                    objectName: "boardLinks"
                    anchors.fill: parent
                    // The dashes' offset: moving along a link being worked on.
                    property real march: 0
                    property int drawn: 0
                    // A link badge is a hit target: tapping it filters the panel to that
                    // pair. This canvas sits ON TOP of the cards, so the area must decide on
                    // PRESS: a press that is not on a badge is not ours and is handed back,
                    // and the press then falls through to the card underneath. Accepting
                    // every press here killed every card tap on the board (2026-10-10).
                    MouseArea {
                        anchors.fill: parent
                        onPressed: (mouse) => { mouse.accepted = root.badgeAt(root.badgeHit, mouse.x, mouse.y) !== "" }
                        onClicked: (mouse) => {
                            var pair = root.badgeAt(root.badgeHit, mouse.x, mouse.y)
                            if (pair !== "") root.linkFilter = pair
                        }
                    }
                    Connections { target: root; function onBoardEdgeListChanged() { links.requestPaint() } }
                    Timer {
                        interval: 90; repeat: true
                        running: board.visible && root.boardEdgeList.some(function(e) { return e.state === "working" })
                        onTriggered: { links.march = (links.march + 1.5) % 11; links.requestPaint() }
                    }
                    function rectOf(key) {
                        for (var i = 0; i < boardFlow.children.length; i++) {
                            var c = boardFlow.children[i]
                            if (c.cardKey === key) return { x: c.x, y: c.y + boardFlow.y, w: c.width, h: c.height }
                        }
                        return null
                    }
                    onPaint: {
                        var ctx = getContext("2d")
                        ctx.reset()
                        var es = root.boardEdgeList, n = 0
                        // Several tasks between the same two cards: each its own curve.
                        var seen = {}
                        for (var i = 0; i < es.length; i++) {
                            var a = rectOf(es[i].from), b = rectOf(es[i].to)
                            if (!a || !b) continue
                            var pair = es[i].from + ">" + es[i].to, k = seen[pair] || 0
                            seen[pair] = k + 1
                            var pts = root.linkCurve(a, b, k * root.sz(10), root.sz(30))
                            root.drawDashed(ctx, pts, root.edgeTint(es[i].state), es[i].state === "working" ? march : 0, root.sz(2))
                            n++
                        }
                        drawn = n
                        // The links carry their tasks: one badge per PAIR, at the middle of the
                        // curve between them, saying how many and - when it is not simply working -
                        // why it is coloured that way. A link that needs a person should say so
                        // where the person is looking.
                        var badges = root.boardLinkData
                        var hits = []
                        for (var m = 0; m < badges.length; m++) {
                            var lb = badges[m]
                            var ra = rectOf(lb.from), rb = rectOf(lb.to)
                            if (!ra || !rb) continue
                            var label = root.linkLabel(lb)
                            if (label === "") continue
                            var lp = root.linkCurve(ra, rb, 0, root.sz(30))
                            // The cubic at t=0.5: (p0 + 3p1 + 3p2 + p3) / 8.
                            var mx = (lp[0].x + 3 * lp[1].x + 3 * lp[2].x + lp[3].x) / 8
                            // The CANVAS's height, not ctx.height: a QML Context2D has no
                            // height, so badgeY got undefined, returned NaN and every badge
                            // was drawn at NaN - invisible, untappable, and the filter with
                            // it. A pure check on badgeY could not see this (2026-10-10).
                            var my = root.badgeY((lp[0].y + 3 * lp[1].y + 3 * lp[2].y + lp[3].y) / 8,
                                                 links.height, root.sz(34))
                            ctx.font = root.fs(9) + "px monospace"
                            var bw = ctx.measureText(label).width + root.sz(8)
                            ctx.fillStyle = root.cVoid
                            ctx.fillRect(mx - bw / 2, my - root.sz(7), bw, root.sz(14))
                            ctx.strokeStyle = root.edgeTint(lb.tone)
                            ctx.lineWidth = 1
                            ctx.strokeRect(mx - bw / 2, my - root.sz(7), bw, root.sz(14))
                            ctx.fillStyle = root.edgeTint(lb.tone)
                            ctx.textAlign = "center"
                            ctx.textBaseline = "middle"
                            ctx.fillText(label, mx, my)
                            // Where this badge is, so a tap on it can filter the panel
                            // to that pair. Recorded here because this is the only place
                            // that knows where the badge ended up.
                            hits.push({ x: mx - bw / 2, y: my - root.sz(7), w: bw, h: root.sz(14),
                                        // The SAME key the panel filters on (both
                                        // directions are one link), or the tap filters to a
                                        // pair no row has and the panel comes out empty - which
                                        // is exactly what the live pass saw (2026-10-10).
                                        pair: pairKeyOf(lb.from, lb.to) })
                        }
                        root.badgeHit = hits
                    }
                }
            }
        }
        // The tasks panel: every task on every machine, grouped as a person
        // needs them, BESIDE the board whose links are those same tasks. A link
        // is one task or several; this is the list of them, in the order that
        // matters - what is waiting on a person first.
        Rectangle {
            id: taskPanel
            objectName: "taskPanel"
            // Also shown when a filter is on and matches nothing: otherwise filtering to a
            // pair with no tasks left hides the panel AND the only way back to all tasks.
            visible: root.boardMode && (root.taskPanelList.length > 0 || root.linkFilter !== "")
            Layout.preferredWidth: Math.min(root.sz(380), Math.max(root.sz(240), root.width * 0.32))
            Layout.fillHeight: true
            color: "transparent"
            ScrollView {
                anchors.fill: parent
                clip: true
                contentWidth: availableWidth
                Column {
                    width: taskPanel.width
                    spacing: root.sz(2)
                    // What the panel is filtered to, and the way back to everything.
                    Lnk {
                        objectName: "allTasks"
                        visible: root.linkFilter !== ""
                        text: "x all tasks  (" + root.pairLabel(root.linkFilter) + ")"
                        font.pixelSize: root.fs(10)
                        base: cAmber
                        onClicked: root.linkFilter = ""
                    }
                    Repeater {
                        model: root.taskPanelList
                        delegate: Item {
                            id: trow
                            required property var modelData
                            width: taskPanel.width
                            height: root.rowHeightFor(trow.modelData)
                            // 75 rows in Done, unacked is a wall nobody clears one tap at a
                            // time. The header offers it once; each ack still goes to the
                            // worker's agent, and only to tasks whose state says so.
                            Lnk {
                                objectName: "ackAll"
                                anchors.right: parent.right
                                anchors.rightMargin: root.sz(14)
                                anchors.top: parent.top
                                anchors.topMargin: root.sz(6)
                                visible: trow.modelData.kind === "header" && trow.modelData.group === "unacked"
                                text: "ACK all"; base: cAmber; font.pixelSize: root.fs(9)
                                onClicked: Qt.callLater(root.ackAllUnacked)
                            }
                            Lnk {
                                objectName: "showDone"
                                anchors.right: parent.right
                                anchors.rightMargin: root.sz(80)
                                anchors.top: parent.top
                                anchors.topMargin: root.sz(6)
                                visible: trow.modelData.kind === "header" && trow.modelData.group === "unacked"
                                text: root.showDone ? "hide" : "show"; base: cPhosphor; font.pixelSize: root.fs(9)
                                onClicked: root.showDone = !root.showDone
                            }
                            Text {
                                anchors.left: parent.left; anchors.right: parent.right; anchors.top: parent.top
                                anchors.topMargin: root.sz(6)
                                visible: trow.modelData.kind === "header"
                                text: root.headerText(trow.modelData)
                                color: trow.modelData.kind === "header" && trow.modelData.group === "needs-you" ? cAmber : cAsh
                                font.family: "monospace"; font.pixelSize: root.fs(10); font.bold: true
                            }
                            MouseArea {
                                anchors.fill: parent
                                enabled: trow.modelData.kind === "task"
                                cursorShape: Qt.PointingHandCursor
                                onClicked: Qt.callLater(function() { root.openTaskRow(trow.modelData) })
                            }
                            Column {
                                visible: trow.modelData.kind === "task"
                                anchors.left: parent.left; anchors.top: parent.top
                                anchors.right: ackLnk.visible ? ackLnk.left : parent.right
                                anchors.rightMargin: ackLnk.visible ? root.sz(4) : 0
                                Text {
                                    width: parent.width; elide: Text.ElideRight
                                    text: trow.modelData.kind === "task" ? trow.modelData.title : ""
                                    color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11)
                                }
                                Text {
                                    width: parent.width; elide: Text.ElideRight
                                    text: trow.modelData.kind === "task"
                                          ? root.rowSecondLine(trow.modelData, root.nowMs) : ""
                                    color: root.edgeTint(trow.modelData.kind === "task" ? trow.modelData.group : "")
                                    font.family: "monospace"; font.pixelSize: root.fs(9)
                                }
                                // The question, on both groups waiting for an answer: nobody
                                // should have to open the session to read it. Three lines.
                                Text {
                                    width: parent.width
                                    visible: text !== ""
                                    wrapMode: Text.Wrap
                                    maximumLineCount: 3
                                    elide: Text.ElideRight
                                    text: trow.modelData.kind === "task" ? root.rowQuestion(trow.modelData) : ""
                                    color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9)
                                }
                                // What the reader can DO about it. nudge is Blocked only: the
                                // agent answers 409 when the asker is not an agent session.
                                Row {
                                    spacing: root.sz(10)
                                    visible: trow.modelData.kind === "task"
                                             && (root.canAnswer(trow.modelData) || root.canNudge(trow.modelData))
                                    Lnk {
                                        objectName: "answerLnk"
                                        visible: root.canAnswer(trow.modelData) && !trow.modelData.answered
                                        text: "answer"; base: cPhosphor; font.pixelSize: root.fs(9)
                                        onClicked: Qt.callLater(function() {
                                            root.cancelArm = ""
                                            root.answerFor = (root.answerFor === trow.modelData.id ? "" : trow.modelData.id)
                                        })
                                    }
                                    Text {
                                        visible: !!trow.modelData.answered
                                        text: "answered \u00b7 waiting for the agent"
                                        color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(9)
                                    }
                                    Lnk {
                                        objectName: "nudgeLnk"
                                        visible: root.canNudge(trow.modelData)
                                        text: "nudge"; base: cAsh; font.pixelSize: root.fs(9)
                                        onClicked: Qt.callLater(function() { root.nudgeTask(trow.modelData) })
                                    }
                                    Lnk {
                                        objectName: "cancelLnk"
                                        visible: root.canCancel(trow.modelData)
                                        text: root.cancelLabel(root.cancelArm === trow.modelData.id)
                                        base: cRust; font.pixelSize: root.fs(9)
                                        onClicked: Qt.callLater(function() {
                                            if (root.cancelArm === trow.modelData.id) {
                                                root.cancelArm = ""
                                                root.cancelTask(trow.modelData)
                                            } else {
                                                root.answerFor = ""
                                                root.cancelArm = trow.modelData.id
                                            }
                                        })
                                    }
                                }
                            }
                            // The inline answer field, on the row being answered. Its text is
                            // NOT bound to anything - SEND reads the field - so there is
                            // nothing to loop.
                            TextField {
                                id: answerField
                                objectName: "answerField"
                                visible: trow.modelData.kind === "task" && root.answerFor === trow.modelData.id
                                anchors.left: parent.left; anchors.right: parent.right
                                anchors.rightMargin: root.sz(60)
                                anchors.top: parent.top; anchors.topMargin: root.sz(74)
                                height: root.sz(22)
                                placeholderText: "answer in the asker's place"
                                placeholderTextColor: cAsh; color: cBone
                                font.family: "monospace"; font.pixelSize: root.fs(9)
                                background: Rectangle {
                                    color: cPanel; radius: root.sz(3); border.width: 1
                                    border.color: answerField.activeFocus ? cPhosphor : cRust
                                }
                                onVisibleChanged: if (visible) text = ""
                                Keys.onReturnPressed: function(ev) {
                                    root.answerTask(trow.modelData, answerField.text)
                                }
                            }
                            Lnk {
                                objectName: "sendLnk"
                                visible: trow.modelData.kind === "task" && root.answerFor === trow.modelData.id
                                anchors.right: parent.right
                                anchors.rightMargin: root.sz(14)
                                anchors.top: parent.top; anchors.topMargin: root.sz(76)
                                text: "SEND"; base: cPhosphor; font.pixelSize: root.fs(9)
                                onClicked: Qt.callLater(function() {
                                    root.answerTask(trow.modelData, answerField.text)
                                })
                            }
                            // A finished task still owes an ack: that is the one thing a person
                            // must be able to say back, and only where it does something. On top
                            // of the row's MouseArea (so a click here does not also open the
                            // session), and clear of the scrollbar, which sits over the right
                            // edge - the first live pass scrolled the list instead of acking.
                            Lnk {
                                id: ackLnk
                                objectName: "ackLnk"
                                anchors.right: parent.right
                                anchors.rightMargin: root.sz(14)
                                anchors.top: parent.top
                                anchors.topMargin: root.sz(6)
                                visible: trow.modelData.kind === "task" && trow.modelData.group === "unacked"
                                text: "ACK"; base: cAmber; font.pixelSize: root.fs(9)
                                onClicked: Qt.callLater(function() { root.ackTask(trow.modelData) })
                            }
                        }
                    }
                }
            }
        }
        }
    }

    // What a tag says on hover, drawn in the view rather than as a ToolTip:
    // a ToolTip is a popup Qt shares per window, and the list's rows are made
    // again on every refresh; one made again under the mouse left the popup
    // with an item that was gone, and the next mouse event crashed Basecamp
    // in QQuickPopup::overlayEvent (2026-10-19).
    property var hintFor: null
    property string hintText: ""
    property point hintAt: Qt.point(0, 0)
    function showHint(item, text) {
        if (text) {
            root.hintFor = item
            root.hintText = text
            root.hintAt = item.mapToItem(root, 0, item.height + root.sz(4))
        } else if (root.hintFor === item) {
            root.hintFor = null
            root.hintText = ""
        }
    }
    Rectangle {
        objectName: "hoverHint"
        visible: root.hintText !== ""
        z: 1000
        x: Math.max(0, Math.min(root.hintAt.x, root.width - width))
        y: Math.min(root.hintAt.y, root.height - height)
        width: Math.min(hintLabel.implicitWidth, root.width * 0.6) + root.sz(12)
        height: hintLabel.implicitHeight + root.sz(8)
        radius: root.sz(4); color: cPanel; border.color: cLine; border.width: 1
        Text { id: hintLabel; anchors.centerIn: parent; width: parent.width - root.sz(12); text: root.hintText
               color: cBone; font.family: "monospace"; font.pixelSize: root.fs(10); wrapMode: Text.Wrap }
    }

    // A session in a cage, by its name: a tag in the cage's violet, its
    // details (image, nix, GitHub login) on hover and in the line below.
    component CageTag: Text {
        id: ctag
        required property var sess
        objectName: "cageTag"
        visible: !!(sess && sess.cage)
        // SEALED in amber for code nobody vouches for (ADR-045).
        text: sess && sess.cage && sess.cage.sealed ? "SEALED" : "CAGED"
        color: sess && sess.cage && sess.cage.sealed ? cAmber : cViolet
        font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1; font.bold: true
        leftPadding: root.sz(5); rightPadding: root.sz(5); topPadding: root.sz(1); bottomPadding: root.sz(1)
        Rectangle { anchors.fill: parent; z: -1; radius: root.sz(4); color: "transparent"; border.color: ctag.color; border.width: 1 }
        MouseArea { id: ctagMouse; anchors.fill: parent; hoverEnabled: true; acceptedButtons: Qt.NoButton
                     onContainsMouseChanged: root.showHint(ctag, containsMouse ? (sess && sess.cage ? "in a cage: " + root.cageWords(sess.cage) + (sess.cage.outbox ? "; results in " + sess.cage.outbox : "") : "") : "") }
        Component.onDestruction: root.showHint(ctag, "")
    }

    // Out of quota, by the name: when it comes back; why, on hover.
    component QuotaTag: Text {
        id: qtag
        required property var sess
        objectName: "quotaTag"
        visible: !!(sess && sess.limited)
        text: root.quotaLabel(sess ? sess.limited : null)
        color: cAmber
        font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1; font.bold: true
        leftPadding: root.sz(5); rightPadding: root.sz(5); topPadding: root.sz(1); bottomPadding: root.sz(1)
        Rectangle { anchors.fill: parent; z: -1; radius: root.sz(4); color: "transparent"; border.color: cAmber; border.width: 1 }
        MouseArea { id: qtagMouse; anchors.fill: parent; hoverEnabled: true; acceptedButtons: Qt.NoButton
                     onContainsMouseChanged: root.showHint(qtag, containsMouse ? (sess && sess.limited ? sess.limited.reason : "") : "") }
        Component.onDestruction: root.showHint(qtag, "")
    }

    // A lit dot, still: beside "WORKING" or "NEEDS YOU" it says enough, and
    // anything that moves repaints the window. A running Qt Quick animation
    // repaints all of it at vsync for as long as it runs: on the Duet tablet
    // ~53 frames a second and 72% of the main thread with the view idle
    // (duet/duet, 2026-10-15). No infinite animations here.
    component Pulse: Rectangle {
        property color tint: cPhosphor
        width: root.sz(8); height: width; radius: width / 2
        color: tint
    }

    Rectangle {
        id: agentsPanel
        anchors.fill: parent
        visible: root.agentsOpen
        z: 50
        color: cVoid


        RowLayout {
            anchors.fill: parent
            anchors.margins: root.sz(20)
            spacing: root.sz(18)

            // --- machines and their sessions ---------------------------------
            // Exactly as wide as set: a preferred width alone let the
            // conversation's longest line take room from it.
            // On the board it gives way to the cards, and comes back beside a
            // session opened from one: what needs the owner stays in sight.
            ColumnLayout {
                objectName: "agentList"
                visible: !root.boardMode || root.agentOpen !== null || root.agentCreating
                Layout.preferredWidth: root.listWidthPx()
                Layout.minimumWidth: root.listWidthPx()
                Layout.maximumWidth: root.listWidthPx()
                Layout.fillHeight: true
                spacing: root.sz(10)

                RowLayout {
                    // As wide as the list and no wider: with "goals" beside the
                    // other links it outgrew a narrow list and widened it, so
                    // the title gives way instead.
                    Layout.fillWidth: true
                    Layout.maximumWidth: root.listWidthPx()
                    spacing: 8
                    Pulse {}
                    Text { text: "AGENTS"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5
                           Layout.fillWidth: true; Layout.minimumWidth: 0; elide: Text.ElideRight }
                    // The session quota at a glance: amber from half, red from 80%.
                    Lnk { visible: root.haveCore; text: root.usageGlance ? "usage " + root.usageGlance.percent + "%" : "usage"
                          base: !root.usageGlance ? cAsh : root.usageGlance.level === 2 ? cRust : root.usageGlance.level === 1 ? cAmber : cAsh
                          font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.openUsage) }
                    Lnk { visible: root.haveCore; text: "voice"; base: cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.openVoice) }
                    Lnk { visible: root.haveCore; objectName: "toGoals"; text: root.goalsWaiting > 0 ? "goals · " + root.goalsWaiting : "goals"
                          base: root.goalsWaiting > 0 ? cAmber : cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.showGoals) }
                    Lnk { visible: root.haveCore; objectName: "toRoutines"; text: "routines"; base: cAsh; font.pixelSize: root.fs(10)
                          onClicked: { root.hideGoals(); Qt.callLater(root.showRoutines) } }
                    Lnk { visible: root.haveCore; objectName: "toBoard"; text: "board"; base: cAsh; font.pixelSize: root.fs(10); onClicked: { root.hideGoals(); Qt.callLater(root.showBoard) } }
                }
                // The meshes, when there is more than one: all, or one of them.
                Flow {
                    objectName: "meshSwitch"
                    Layout.fillWidth: true
                    visible: root.meshNames.length > 1 || root.meshPick !== ""
                    spacing: root.sz(8)
                    Repeater {
                        model: [""].concat(root.meshNames)
                        delegate: Text {
                            id: mchoice
                            required property var modelData
                            readonly property bool on: root.meshPick === mchoice.modelData
                            text: mchoice.modelData === "" ? "all" : mchoice.modelData
                            color: on ? cVoid : root.meshTint(mchoice.modelData)
                            font.family: "monospace"; font.pixelSize: root.fs(10)
                            leftPadding: root.sz(10); rightPadding: root.sz(10); topPadding: root.sz(4); bottomPadding: root.sz(4)
                            Rectangle { anchors.fill: parent; z: -1; radius: root.sz(10)
                                        color: mchoice.on ? root.meshTint(mchoice.modelData) : "transparent"; border.color: root.meshTint(mchoice.modelData) }
                            MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor; onClicked: root.pickMesh(mchoice.modelData) }
                        }
                    }
                }
                Text {
                    Layout.fillWidth: true
                    visible: root.haveCore && root.agentHosts.length > 0 && root.shownHosts.length === 0
                    wrapMode: Text.Wrap
                    text: "No agents on " + root.meshPick + " yet."
                    color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                }
                Text {
                    Layout.fillWidth: true
                    visible: !root.haveCore
                    wrapMode: Text.Wrap
                    text: "Agents need shrooms_agents_core, which runs inside Basecamp."
                    color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                }
                Text {
                    Layout.fillWidth: true
                    visible: root.haveCore && root.agentHosts.length === 0
                    wrapMode: Text.Wrap
                    text: root.noMesh
                          ? "Looking for the agent on this machine… Install shrooms-agent and it serves here on its own socket, no mesh needed. With Shrooms, your other machines and your phone join in."
                          : "Looking for agents among the reachable peers… An agent is shrooms-agent on one of your machines, on its mesh address, port 7387."
                    color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                }

                // A ScrollView over a Column, not a ListView: the hosts are a
                // new array every round of finding, and a ListView given a
                // new model rebuilds and goes back to the top — the list
                // jumped up under the reader on every refresh (2026-10-07).
                ScrollView {
                    id: hostList
                    Layout.fillWidth: true
                    Layout.fillHeight: true
                    clip: true
                    contentWidth: availableWidth
                    Column {
                        width: hostList.availableWidth
                        spacing: root.sz(6)
                    Column {
                        width: hostList.availableWidth
                        spacing: root.sz(6)
                        bottomPadding: root.starredSessions.length > 0 ? root.sz(10) : 0
                        Text {
                            visible: root.starredSessions.length > 0
                            text: "🍄  STARRED"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(11); font.letterSpacing: 1.5
                        }
                        Repeater {
                            model: root.starredKeys
                            delegate: SessionCard {
                                required property string modelData
                                readonly property var item: root.starredByKey[modelData]
                                visible: !!item
                                width: hostList.availableWidth
                                host: item ? root.hostFor(item.host, item.sess) : ({ name: "", sessions: [] })
                                sess: item ? item.sess : ({ name: "" })
                                showHost: true
                            }
                        }
                    }
                    Repeater {
                    model: root.hostKeys
                    delegate: Column {
                        id: hostCol
                        required property string modelData
                        readonly property string key: modelData
                        // Under the old name, so the rows below read as they did.
                        readonly property var hostData: root.hostByKey[key] || ({ name: "", mesh: "", sessions: [] })
                        // Its unstarred sessions by name, kept while the names
                        // are: the cards stay and their data updates in place.
                        property var sessKeys: []
                        readonly property string sessKeyStr: root.listed(hostData).map(function(x) { return x.name }).join("\n")
                        onSessKeyStrChanged: if (sessKeys.join("\n") !== sessKeyStr) sessKeys = sessKeyStr === "" ? [] : sessKeyStr.split("\n")
                        Component.onCompleted: sessKeys = sessKeyStr === "" ? [] : sessKeyStr.split("\n")
                        width: hostList.availableWidth
                        spacing: root.sz(6)
                        readonly property bool up: root.hostReachable(hostCol.hostData)
                        RowLayout {
                            width: parent.width
                            spacing: 8
                            Rectangle { width: root.sz(9); height: width; radius: width / 2; color: "transparent"; border.width: 2; border.color: root.meshTint(hostCol.hostData.mesh) }
                            Text { text: hostCol.hostData.name; color: hostCol.hostData.here ? cPhosphor : cBone; font.family: "monospace"; font.pixelSize: root.fs(14) }
                            Text { visible: !!hostCol.hostData.here; objectName: "hereTag"; text: "THIS MACHINE"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1 }
                            Text { visible: !hostCol.up; text: "offline · seen " + root.clock(hostCol.hostData.lastSeen); color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
                            // The meshes give way on a narrow panel, cut short:
                            // "+ session" stays (it was pushed out, 2026-10-19).
                            Text { objectName: "hostMeshes"; Layout.fillWidth: true; Layout.minimumWidth: 0; elide: Text.ElideRight
                                   text: hostCol.hostData.meshes && hostCol.hostData.meshes.length ? hostCol.hostData.meshes.join(" · ") : hostCol.hostData.mesh
                                   color: root.meshTint(hostCol.hostData.mesh); font.family: "monospace"; font.pixelSize: root.fs(10) }
                            Lnk { objectName: "newSessionLink"; visible: hostCol.up; text: "+ session"; onClicked: {
                                newSession.host = hostCol.hostData
                                root.agentCreating = true
                                Qt.callLater(function() { root.loadHarnesses(hostCol.hostData); root.loadConversations(hostCol.hostData) })
                            } }
                        }
                        Text {
                            visible: hostCol.hostData.sessions.length === 0
                            text: "no sessions yet"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                        }
                        Text {
                            visible: hostCol.hostData.sessions.length > 0 && root.listed(hostCol.hostData).length === 0
                            text: root.unstarred(hostCol.hostData).length === 0 ? "all starred" : "all starred or inactive"
                            color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                        }
                        Repeater {
                            model: hostCol.sessKeys
                            delegate: SessionCard {
                                required property string modelData
                                readonly property var found: root.sessionIn(hostCol.hostData, modelData)
                                visible: !!found
                                width: hostCol.width
                                host: root.hostFor(hostCol.hostData, found)
                                sess: found || ({ name: modelData })
                            }
                        }
                    }
                    }
                    Column {
                        objectName: "inactiveSection"
                        visible: root.inactiveSessions.length > 0
                        width: hostList.availableWidth
                        spacing: root.sz(6)
                        topPadding: root.sz(10)
                        Lnk {
                            objectName: "inactiveToggle"
                            text: (root.showInactive ? "▾ " : "▸ ") + "INACTIVE · " + root.inactiveSessions.length
                            onClicked: root.showInactive = !root.showInactive
                        }
                        Text {
                            visible: root.showInactive
                            width: parent.width; wrapMode: Text.WordWrap
                            text: "Nothing for 3 days. Still running; each comes back up when it does anything."
                            color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                        }
                        Repeater {
                            model: root.showInactive ? root.inactiveKeys : []
                            delegate: SessionCard {
                                required property string modelData
                                readonly property var item: root.inactiveByKey[modelData]
                                visible: !!item
                                width: hostList.availableWidth
                                host: item ? root.hostFor(item.host, item.sess) : ({ name: "", sessions: [] })
                                sess: item ? item.sess : ({ name: "" })
                                showHost: true
                            }
                        }
                    }
                    }
                }
            }

            // The divider: drag to resize the list; double-click for the
            // default width.
            Item {
                visible: !root.boardMode || root.agentOpen !== null || root.agentCreating
                Layout.fillHeight: true
                Layout.preferredWidth: root.sz(9)
                Rectangle {
                    anchors.horizontalCenter: parent.horizontalCenter
                    width: dividerMouse.containsMouse || dividerMouse.pressed ? 3 : 1
                    height: parent.height
                    color: dividerMouse.containsMouse || dividerMouse.pressed ? cPhosphor : cLine
                }
                MouseArea {
                    id: dividerMouse
                    anchors.fill: parent
                    hoverEnabled: true
                    cursorShape: Qt.SplitHCursor
                    property real startX: 0
                    property real startWidth: 0
                    onPressed: function(ev) { startX = mapToItem(agentsPanel, ev.x, 0).x; startWidth = root.listWidth }
                    onPositionChanged: function(ev) {
                        if (!pressed) return
                        var dx = mapToItem(agentsPanel, ev.x, 0).x - startX
                        var px = Math.max(root.sz(200), Math.min(root.sz(startWidth) + dx, agentsPanel.width * 0.6))
                        root.listWidth = px / root.uiScale
                    }
                    onReleased: root.savePref("agent_list_width", Math.round(root.listWidth))
                    onDoubleClicked: { root.listWidth = 320; root.savePref("agent_list_width", 320) }
                }
            }

            // --- the conversation -------------------------------------------
            // Its width is what is left, never what its text would like: an
            // implicit width from a long line made it grow and the list shrink.
            BoardView {
                visible: root.boardMode && root.agentOpen === null && !root.agentCreating
                Layout.fillWidth: true
                Layout.fillHeight: true
            }
            GoalsView {
                visible: root.goalsMode && root.agentOpen === null && !root.agentCreating
                Layout.fillWidth: true
                Layout.fillHeight: true
            }
            RoutinesView {
                visible: root.routinesMode && root.agentOpen === null && !root.agentCreating
                Layout.fillWidth: true
                Layout.fillHeight: true
            }

            ColumnLayout {
                visible: (!root.boardMode || root.agentOpen !== null || root.agentCreating) &&
                         !((root.goalsMode || root.routinesMode) && root.agentOpen === null && !root.agentCreating)
                Layout.fillWidth: true
                Layout.preferredWidth: 0
                Layout.minimumWidth: 0
                Layout.fillHeight: true
                spacing: root.sz(8)

                // Opened from the goals: back to them.
                RowLayout {
                    visible: root.goalsMode && root.agentOpen !== null
                    spacing: 8
                    Lnk { objectName: "backToGoals"; text: "← goals"; font.pixelSize: root.fs(11)
                          onClicked: Qt.callLater(root.showGoals) }
                }
                // On the board, a session is the whole panel; back to the board.
                RowLayout {
                    visible: root.boardMode
                    spacing: 8
                    Lnk { objectName: "backToBoard"; text: "← board"; font.pixelSize: root.fs(11)
                          onClicked: Qt.callLater(root.showBoard) }
                    Text { visible: root.agentOpen !== null; text: root.agentOpen ? root.agentOpen.name : ""; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                }

                // New session form, in place of the conversation.
                ColumnLayout {
                    id: newSession
                    property var host: null
                    visible: root.agentCreating
                    Layout.fillWidth: true
                    spacing: root.sz(8)
                    Text { text: "NEW SESSION ON " + (newSession.host ? newSession.host.name.toUpperCase() : ""); color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5 }
                    Text { text: "A name and a directory on that machine, like a cl session. ~ is that machine's home."; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                    TextField { id: nsName; Layout.fillWidth: true; placeholderTextColor: cAsh; placeholderText: "name"; color: cBone; font.family: "monospace"; background: Rectangle { color: cPanel; border.color: nsName.activeFocus ? cPhosphor : cLine; radius: 6 } }
                    TextField { id: nsDir; Layout.fillWidth: true; placeholderTextColor: cAsh; text: "~/"; placeholderText: "directory"; color: cBone; font.family: "monospace"; background: Rectangle { color: cPanel; border.color: nsDir.activeFocus ? cPhosphor : cLine; radius: 6 } }
                    // Which coding agent, when the machine has more than Claude Code.
                    Row {
                        visible: root.harnesses.length > 1
                        spacing: root.sz(8)
                        Repeater {
                            model: root.harnesses
                            delegate: Rectangle {
                                id: hchip
                                required property var modelData
                                readonly property bool on: root.nsHarness === hchip.modelData.name
                                width: hText.implicitWidth + root.sz(20); height: hText.implicitHeight + root.sz(10)
                                radius: root.sz(8)
                                color: on ? cPhosphor : "transparent"; border.color: on ? cPhosphor : cLine
                                Text { id: hText; anchors.centerIn: parent; text: hchip.modelData.title + (hchip.modelData.caged_only ? " (caged)" : "")
                                       color: hchip.on ? cVoid : cBone; font.family: "monospace"; font.pixelSize: root.fs(11) }
                                MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor
                                            onClicked: { root.nsHarness = hchip.modelData.name; if (hchip.modelData.caged_only) root.nsCage = true } }
                            }
                        }
                    }
                    // Claude Code not logged in on that machine: log it in
                    // here, rather than start a session that only answers
                    // "Not logged in" (ADR-081).
                    ColumnLayout {
                        objectName: "claudeLogin"
                        visible: root.nsHarness === "claude" && (root.loginNeeded || root.loginFlow !== null)
                        Layout.fillWidth: true
                        spacing: root.sz(6)
                        Timer {
                            interval: 2000; repeat: true
                            running: parent.visible && root.loginFlow !== null && root.loginFlow.state === "checking"
                            onTriggered: root.loginPoll(newSession.host)
                        }
                        Text {
                            Layout.fillWidth: true; wrapMode: Text.Wrap
                            text: !root.loginFlow ? "Claude Code is not logged in on " + (newSession.host ? newSession.host.name : "this machine") + ": its sessions would only answer \"Not logged in\". Log it in from here — the login stays on that machine, for all its sessions."
                                : root.loginFlow.state === "waiting" ? "Sign in on the page that opened, then paste the code it shows here."
                                : root.loginFlow.state === "checking" ? "checking the code…"
                                : root.loginFlow.state === "done" ? "logged in" + (root.claudeLogin && root.claudeLogin.email ? " as " + root.claudeLogin.email : "") + " — sessions there can start now"
                                : "the login failed: " + (root.loginFlow.error || "")
                            color: root.loginFlow && root.loginFlow.state === "done" ? cPhosphor : root.loginFlow && root.loginFlow.state === "failed" ? cAmber : cAsh
                            font.family: "monospace"; font.pixelSize: root.fs(10)
                        }
                        RowLayout {
                            visible: root.loginFlow !== null && root.loginFlow.state === "waiting"
                            Layout.fillWidth: true
                            TextField { id: loginCodeField; objectName: "loginCode"; Layout.fillWidth: true; placeholderTextColor: cAsh; placeholderText: "code from the sign-in page"
                                        text: root.loginCode; onTextChanged: root.loginCode = text; onAccepted: root.loginSend(newSession.host)
                                        color: cBone; font.family: "monospace"; background: Rectangle { color: cPanel; border.color: loginCodeField.activeFocus ? cPhosphor : cLine; radius: 6 } }
                            Lnk { text: "send"; onClicked: root.loginSend(newSession.host) }
                        }
                        RowLayout {
                            spacing: root.sz(12)
                            Lnk { objectName: "loginStart"; visible: !root.loginFlow || root.loginFlow.state === "failed"
                                  text: root.loginFlow ? "try again" : "log in"; onClicked: root.loginStart(newSession.host) }
                            Lnk { visible: root.loginFlow !== null && root.loginFlow.state === "waiting"; text: "open the page again"; base: cAsh
                                  onClicked: root.openUrl(root.loginFlow.url) }
                            Lnk { visible: root.loginFlow !== null && root.loginFlow.state === "waiting"; text: "copy the link"; base: cAsh
                                  onClicked: { root.copyText(root.loginFlow.url); root.said = "copied the sign-in link"; root.saidBad = false } }
                            Lnk { visible: root.loginFlow !== null && (root.loginFlow.state === "waiting" || root.loginFlow.state === "checking"); text: "cancel"; base: cAsh
                                  onClicked: root.loginCancel(newSession.host) }
                        }
                    }
                    CheckBox { id: nsAuto; visible: root.harnessApproves(root.nsHarness); text: "auto-approve — never ask, like --dangerously-skip-permissions"; contentItem: Text { leftPadding: nsAuto.indicator.width + 6; text: nsAuto.text; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); verticalAlignment: Text.AlignVCenter } }
                    CheckBox {
                        id: nsCageBox
                        objectName: "nsCage"
                        visible: root.cageStatus !== null
                        checked: root.nsCage
                        enabled: !root.harnessCagedOnly(root.nsHarness)
                        onToggled: root.nsCage = checked
                        text: (root.harnessCagedOnly(root.nsHarness) ? "in a cage: not installed on this machine, it runs only in one. " : "in a cage — ") + root.cageNote(root.cageStatus)
                        contentItem: Text { leftPadding: nsCageBox.indicator.width + 6; text: nsCageBox.text; color: cAsh; wrapMode: Text.Wrap; font.family: "monospace"; font.pixelSize: root.fs(10); verticalAlignment: Text.AlignVCenter }
                        Layout.fillWidth: true
                    }
                    CageOptions { visible: root.nsCage && root.cageStatus !== null; Layout.fillWidth: true; Layout.leftMargin: root.sz(24) }
                    RowLayout {
                        Lnk {
                            text: "create"
                            onClicked: {
                                if (root.createSession(newSession.host, nsName.text.trim(), nsDir.text.trim(), nsAuto.checked)) {
                                    root.agentCreating = false
                                    root.refreshAgents()
                                    root.openSession(newSession.host, nsName.text.trim())
                                    nsName.text = ""
                                }
                            }
                        }
                        Lnk { text: "cancel"; base: cAsh; onClicked: root.agentCreating = false }
                    }

                    // Or carry on one that started somewhere else — in a
                    // terminal, under cl. Resuming keeps writing to the same
                    // conversation, so this continues it rather than copying it.
                    Text {
                        visible: root.nsHarness === "claude"
                        Layout.topMargin: root.sz(14)
                        text: "OR CONTINUE A CONVERSATION FROM " + (newSession.host ? newSession.host.name.toUpperCase() : "")
                        color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(12); font.letterSpacing: 1.5
                    }
                    Text {
                        visible: root.nsHarness === "claude"
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                        text: "Newest first. A terminal still open in the same directory may hold it: stop it before carrying on here, or the two will write over each other's turns."
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                    }
                    Text {
                        visible: root.nsHarness === "claude" && root.conversations.length === 0
                        text: root.conversationsProblem !== "" ? root.conversationsProblem
                            : root.conversationsLoaded ? "none here yet — only conversations that ran in a directory on this machine are listed" : "looking…"
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                    }
                    ListView {
                        id: convList
                        visible: root.nsHarness === "claude"
                        Layout.fillWidth: true
                        Layout.preferredHeight: Math.min(contentHeight, root.sz(420))
                        clip: true
                        spacing: root.sz(6)
                        model: root.conversations
                        delegate: Rectangle {
                            id: conv
                            required property var modelData
                            readonly property bool taken: (conv.modelData.adopted_by || "") !== ""
                            width: convList.width
                            height: convCol.implicitHeight + root.sz(16)
                            radius: root.sz(8)
                            color: cPanel
                            border.color: convMouse.containsMouse && !taken ? cPhosphor : cLine
                            opacity: taken ? 0.6 : 1
                            MouseArea {
                                id: convMouse
                                anchors.fill: parent; hoverEnabled: true
                                cursorShape: conv.taken ? Qt.ArrowCursor : Qt.PointingHandCursor
                                onClicked: if (!conv.taken) Qt.callLater(root.takeOver, newSession.host, conv.modelData)
                            }
                            Column {
                                id: convCol
                                x: root.sz(10); y: root.sz(8); width: parent.width - root.sz(20)
                                spacing: 3
                                RowLayout {
                                    width: parent.width
                                    Text { text: root.shortDir(conv.modelData.dir || "?"); color: cBone; font.family: "monospace"; font.pixelSize: root.fs(12); elide: Text.ElideMiddle; Layout.fillWidth: true }
                                    Text { text: root.clock(root.epoch(conv.modelData.modified)); color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9) }
                                }
                                Text { visible: (conv.modelData.last_user || "") !== ""; width: parent.width; elide: Text.ElideRight
                                       text: "you: " + (conv.modelData.last_user || ""); color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                Text { visible: (conv.modelData.last_assistant || "") !== ""; width: parent.width; elide: Text.ElideRight
                                       text: "claude: " + (conv.modelData.last_assistant || ""); color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                Text { visible: conv.taken; text: "continued here as \"" + (conv.modelData.adopted_by || "") + "\""; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                Repeater {
                                    model: conv.modelData.terminals || []
                                    delegate: RowLayout {
                                        id: term
                                        required property var modelData
                                        spacing: 8
                                        Pulse { tint: cAmber }
                                        Text { text: "open in a terminal: " + (term.modelData.tmux ? "tmux " + term.modelData.tmux : "pid " + term.modelData.pid)
                                               color: cAmber; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                        Lnk { text: "stop it"; base: cRust; font.pixelSize: root.fs(10)
                                              onClicked: Qt.callLater(root.stopTerminal, newSession.host, term.modelData.pid) }
                                    }
                                }
                            }
                        }
                    }
                }

                Text {
                    visible: !root.agentCreating && root.agentOpen === null
                    text: "Pick a session on the left."
                    color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                }

                // Header: the session, its facts, its switches.
                ColumnLayout {
                    visible: !root.agentCreating && root.agentOpen !== null
                    Layout.fillWidth: true
                    spacing: 4
                    RowLayout {
                        spacing: 8
                        // Clicked, it is renamed.
                        Lnk { text: root.agentOpen ? root.agentOpen.session : ""; base: cBone; font.pixelSize: root.fs(16); onClicked: root.askRename() }
                        Pulse { visible: root.agentWorking; }
                        Item { Layout.fillWidth: true }
                    }
                    // What is used while it works, in one line; every setting
                    // in one place behind "settings" (bosgame-ab27/ui-ux's
                    // proposal, 2026-12-20: some fifteen links had wrapped onto
                    // two and three lines).
                    Flow {
                        objectName: "sessionSwitches"
                        Layout.fillWidth: true
                        spacing: root.sz(12)
                        Lnk { visible: root.agentWorking; text: "■ stop"; base: cRust; onClicked: root.stopTurn() }
                        Lnk { text: root.searchOpen ? "close search" : "search"; base: cSky
                              onClicked: { root.searchOpen = !root.searchOpen; if (root.searchOpen) searchField.forceActiveFocus() } }
                        Lnk { readonly property int asking: root.agentInfo && root.agentInfo.file_requests ? root.agentInfo.file_requests.length : 0
                              objectName: "filesLink"; text: "files"; base: cAsh; onClicked: Qt.callLater(root.openFiles) }
                        Lnk { objectName: "settingsLink"; text: "settings"; base: cAsh; onClicked: root.settingAt("") }
                    }
                    // What differs from the default, as badges: tapped, its setting.
                    Flow {
                        objectName: "sessionState"
                        Layout.fillWidth: true
                        Layout.topMargin: root.sz(2)
                        Layout.bottomMargin: root.sz(6)
                        spacing: root.sz(6)
                        visible: root.agentInfo !== null
                        StateBadge { visible: !!(root.agentInfo && root.agentInfo.cage); text: "CAGED"; tint: cViolet; onClicked: Qt.callLater(root.askCage) }
                        StateBadge { visible: !!(root.agentInfo && root.agentInfo.auto_approve) && !(root.agentInfo.caps && !root.agentInfo.caps.approve)
                                     text: "AUTO-APPROVE"; tint: cAmber; onClicked: root.settingAt("") }
                        StateBadge { visible: !!(root.agentInfo && root.agentInfo.model_setting)
                                     text: "★ " + (root.agentInfo ? root.shortModel(root.agentInfo.model_setting || "") : ""); tint: cBone
                                     onClicked: Qt.callLater(root.askModel) }
                        StateBadge { visible: root.whileWorkingNow === "queue"; text: "QUEUES"; tint: cAmber; onClicked: root.settingAt("") }
                        StateBadge { visible: root.autoPlayOn(root.agentOpen); text: "♪"; tint: cPhosphor; onClicked: root.settingAt("") }
                    }
                    // Who asks something of it: one line, until reviewed.
                    Lnk {
                        objectName: "requestLine"
                        readonly property int tasks: root.agentInfo && root.agentInfo.task_requests ? root.agentInfo.task_requests.length : 0
                        readonly property int files: root.agentInfo && root.agentInfo.file_requests ? root.agentInfo.file_requests.length : 0
                        visible: tasks + files > 0
                        text: "▲ " + [tasks > 0 ? (tasks === 1 ? "a caged agent asks to give it a task" : tasks + " caged agents ask to give it a task") : "",
                                      files > 0 ? (files === 1 ? "a file waiting" : files + " files waiting") : ""].filter(function(x) { return x !== "" }).join(" · ") + "   review ›"
                        base: cAmber; font.pixelSize: root.fs(10)
                        onClicked: tasks > 0 ? cagedDialog.open() : Qt.callLater(root.openFiles)
                    }
                    Text {
                        text: root.agentOpen ? [root.agentOpen.name, root.agentOpen.mesh,
                              root.agentInfo ? root.harnessLabel(root.agentInfo.harness) : "",
                              root.agentInfo && root.agentInfo.cage ? "in a cage (" + root.cageWords(root.agentInfo.cage) + ")" + (root.agentInfo.cage.outbox ? ", results in " + root.agentInfo.cage.outbox : "") : "",
                              root.agentInfo ? root.shortModel(root.agentInfo.model) : "",
                              root.agentInfo && (root.agentInfo.skills || []).length ? "good at " + root.agentInfo.skills.map(function(x) { return x.name }).join(", ") : "",
                              root.agentInfo ? root.rateLabel(root.agentInfo.tokens_per_second) : "",
                              root.agentInfo ? root.contextLabel(root.agentInfo.context_used, root.agentInfo.context_window) : "",
                              root.agentKept > 0 ? "offline — as it was " + root.keptWhen(root.agentKept) : "",
                              root.agentConnected ? "" : ("reconnecting" + (root.agentProblem ? " — " + root.agentProblem : ""))
                             ].filter(function(x) { return x !== "" }).join("  ·  ") : ""
                        color: root.agentConnected ? cAsh : cAmber
                        font.family: "monospace"; font.pixelSize: root.fs(10)
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                    }
                    Text {
                        objectName: "cageBuildLine"
                        visible: root.openCageBuild !== null
                        text: root.cageBuildLine(root.openCageBuild)
                        color: cAmber
                        font.family: "monospace"; font.pixelSize: root.fs(10)
                        Layout.fillWidth: true; wrapMode: Text.Wrap
                    }
                    Rectangle {
                        visible: root.agentInfo !== null && root.agentInfo.context_window > 0
                        Layout.fillWidth: true; height: 2; color: cLine
                        Rectangle {
                            readonly property real f: root.agentInfo && root.agentInfo.context_window ? Math.min(1, root.agentInfo.context_used / root.agentInfo.context_window) : 0
                            width: parent.width * f; height: 2
                            color: f >= 0.9 ? cRust : (f >= 0.7 ? cAmber : cPhosphor)
                        }
                    }
                }

                ColumnLayout {
                    visible: !root.agentCreating && root.agentOpen !== null && root.searchOpen
                    Layout.fillWidth: true
                    Layout.fillHeight: true
                    spacing: root.sz(8)
                    TextField {
                        id: searchField
                        Layout.fillWidth: true
                        placeholderText: "search the whole conversation — Enter"
                        placeholderTextColor: cAsh; color: cBone; font.family: "monospace"
                        background: Rectangle { color: cPanel; border.color: searchField.activeFocus ? cSky : cLine; radius: 6 }
                        onAccepted: root.runSearch(text)
                    }
                    RowLayout {
                        spacing: 8
                        Pulse { visible: root.searchBusy; tint: cSky }
                        Text {
                            text: root.searchBusy ? "searching…"
                                : root.searchFound === null ? "Words anywhere in what was typed or answered — also before this agent had it. Case and accents do not matter."
                                : root.searchFound.length === 0 ? "Nothing found."
                                : root.searchFound.length >= 100 ? "the newest 100" : root.searchFound.length + " found"
                            color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                            Layout.fillWidth: true; wrapMode: Text.Wrap
                        }
                    }
                    ListView {
                        id: foundList
                        Layout.fillWidth: true
                        Layout.fillHeight: true
                        clip: true
                        spacing: root.sz(8)
                        model: root.searchFound || []
                        ScrollBar.vertical: ScrollBar {}
                        delegate: Rectangle {
                            id: frow
                            required property var modelData
                            width: foundList.width
                            height: frowCol.implicitHeight + root.sz(16)
                            radius: root.sz(8)
                            color: frowMouse.containsMouse ? cPanel : "transparent"
                            border.color: cLine
                            Column {
                                id: frowCol
                                x: root.sz(8); y: root.sz(8); width: parent.width - root.sz(16)
                                spacing: 4
                                Text {
                                    text: [frow.modelData.role === "user" ? "YOU" : "CLAUDE", root.clock(root.epoch(frow.modelData.time)),
                                           frow.modelData.seq ? "" : "before this agent"].filter(function(x) { return x !== "" }).join("  ·  ")
                                    color: frow.modelData.role === "user" ? cPhosphor : cAsh
                                    font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1
                                }
                                Text {
                                    width: parent.width
                                    text: frow.modelData.snippet
                                    color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11)
                                    wrapMode: Text.Wrap; maximumLineCount: 4; elide: Text.ElideRight
                                }
                            }
                            MouseArea { id: frowMouse; anchors.fill: parent; hoverEnabled: true; cursorShape: Qt.PointingHandCursor
                                        onClicked: Qt.callLater(root.openFound, frow.modelData) }
                        }
                    }
                }

                ListView {
                    id: chatList
                    visible: !root.agentCreating && root.agentOpen !== null && !root.searchOpen
                    Layout.fillWidth: true
                    Layout.fillHeight: true
                    clip: true
                    spacing: root.sz(10)
                    model: chatModel
                    // Nothing to show yet: say what is happening rather than
                    // a blank pane — a session with no copy kept here waits
                    // for its machine.
                    Row {
                        anchors.centerIn: parent
                        visible: root.chatPlaceholder !== ""
                        spacing: root.sz(8)
                        Pulse { visible: !root.agentCaughtUp; anchors.verticalCenter: parent.verticalCenter }
                        Text { text: root.chatPlaceholder; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11) }
                    }
                    ScrollBar.vertical: ScrollBar {
                        onPressedChanged: if (!pressed) root.chatStick = chatList.atYEnd
                    }
                    // Messages measure themselves after they are added, so
                    // the height keeps growing after a scroll to the end: it
                    // is followed for as long as the reader is down there.
                    onContentHeightChanged: if (root.followingEnd(root.chatStick)) root.followEnd()
                    onMovementEnded: root.chatStick = root.followingEnd(chatList.atYEnd)
                    onAtYEndChanged: if (atYEnd && root.followingEnd(root.chatStick)) root.chatStick = true
                    // Scrolling up by any means — the wheel included, which
                    // reports no movement — stops the following. Content
                    // growing never moves the view up, so this is the reader.
                    property real lastY: 0
                    onContentYChanged: {
                        if (contentY < lastY - 2 && !atYEnd) root.chatStick = false
                        lastY = contentY
                    }

                    // Files dropped on the conversation are sent like 📎 ones.
                    DropArea {
                        anchors.fill: parent
                        onDropped: function(drop) {
                            if (!drop.hasUrls) return
                            for (var i = 0; i < drop.urls.length; i++) root.attachFile(drop.urls[i])
                            drop.accept()
                        }
                    }

                    Rectangle {
                        visible: !chatList.atYEnd && chatModel.count > 0
                        anchors.right: parent.right; anchors.bottom: parent.bottom; anchors.margins: root.sz(12)
                        width: root.sz(34); height: width; radius: width / 2
                        color: cPanel; border.color: cPhosphor
                        z: 5
                        Text { anchors.centerIn: parent; text: "↓"; color: cPhosphor; font.pixelSize: root.fs(16) }
                        MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor
                                    onClicked: { root.chatStick = true; chatList.positionViewAtEnd() } }
                    }
                    header: Item {
                        readonly property int firstSeq: root.agentEventsList.length > 0 ? root.agentEventsList[0].seq : 0
                        width: chatList.width
                        height: visible ? root.sz(30) : 0
                        visible: root.agentTailNow !== 0 && firstSeq > 1
                        Lnk {
                            anchors.centerIn: parent
                            text: root.moreLabel(parent.firstSeq - 1)
                            font.pixelSize: root.fs(10)
                            onClicked: Qt.callLater(root.loadMore)
                        }
                    }
                    footer: Item {
                        width: chatList.width
                        height: liveCol.implicitHeight + root.sz(8)
                        Column {
                            id: liveCol
                            width: parent.width
                            topPadding: root.sz(8)
                            spacing: root.sz(8)
                            // What is written and not sent yet: the machine is
                            // unreachable, or it is being sent now.
                            Repeater {
                                model: root.agentQueued
                                delegate: Rectangle {
                                    id: qrow
                                    required property var modelData
                                    width: liveCol.width
                                    height: qcol.implicitHeight + root.sz(16)
                                    radius: root.sz(10)
                                    color: Qt.rgba(0.21, 0.94, 0.63, 0.03)
                                    border.color: Qt.rgba(0.21, 0.94, 0.63, 0.25)
                                    Column {
                                        id: qcol
                                        x: root.sz(10); y: root.sz(8); width: parent.width - root.sz(20)
                                        spacing: 4
                                        RowLayout {
                                            width: parent.width
                                            Pulse { tint: cAsh }
                                            Text { Layout.fillWidth: true; elide: Text.ElideRight; text: root.queuedLabel(qrow.modelData)
                                                   color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1 }
                                            Lnk { text: "cancel"; base: cRust; font.pixelSize: root.fs(9); onClicked: Qt.callLater(root.cancelQueued, qrow.modelData.id) }
                                        }
                                        Text { width: parent.width; wrapMode: Text.Wrap
                                               visible: text !== ""
                                               text: qrow.modelData.kind === "voice" ? "🎤 voice note" : qrow.modelData.text
                                               color: Qt.rgba(0.84, 0.87, 0.89, 0.7); font.family: "monospace"; font.pixelSize: root.fs(12) }
                                        Repeater {
                                            model: qrow.modelData.files || []
                                            delegate: Text {
                                                required property var modelData
                                                text: (modelData.sent ? "📎 ✓ " : "📎 ") + modelData.name
                                                color: cSky; font.family: "monospace"; font.pixelSize: root.fs(10)
                                            }
                                        }
                                    }
                                }
                            }
                            Rectangle {
                                visible: root.agentStreaming !== ""
                                width: parent.width
                                height: streamText.implicitHeight + root.sz(20)
                                color: cPanel; radius: root.sz(10); border.color: cLine
                                TextEdit {
                                    id: streamText
                                    x: root.sz(10); y: root.sz(10); width: parent.width - root.sz(20)
                                    readOnly: true; selectByMouse: true; wrapMode: TextEdit.Wrap
                                    textFormat: TextEdit.RichText
                                    text: root.mdHtml(root.streamingShown) + "<span style=\"color:" + cPhosphor + ";\">▍</span>"
                                    onLinkActivated: function(link) { root.activateLink(link) }
                                    LinkCursor {}
                                    color: cBone; font.family: "monospace"; font.pixelSize: root.fs(12)
                                }
                            }
                            // Where the eye is while it works: stopping the reply
                            // is offered here too, not only in the header, where
                            // a bare "stop" did not say what it stopped.
                            RowLayout {
                                visible: root.agentWorking
                                spacing: 8
                                Pulse {}
                                Text { text: root.agentStreaming === "" ? "thinking…" : "writing…"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                Lnk { text: "■ stop"; base: cRust; font.pixelSize: root.fs(10); onClicked: root.stopTurn() }
                                Lnk { text: "↻ restart"; base: cAsh; font.pixelSize: root.fs(10); onClicked: root.askRestart() }
                            }
                        }
                    }
                    delegate: Item {
                        id: crow
                        required property int index
                        required property real seq
                        required property string kind
                        required property string text
                        required property string by
                        required property real time
                        required property bool earlier
                        required property bool error
                        required property string pid
                        required property string tool
                        required property string description
                        required property string goal
                        required property bool open
                        required property string answer
                        required property bool voice
                        required property bool outside
                        required property string qjson
                        width: chatList.width
                        height: crowCol.implicitHeight

                        Column {
                            id: crowCol
                            width: parent.width
                            spacing: 4

                            Text {
                                visible: crow.earlier && crow.index === 0
                                text: "— earlier, from the transcript —"
                                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                            }
                            Text {
                                visible: !crow.earlier && crow.index > 0 && chatModel.get(crow.index - 1).earlier
                                text: "— with the agent —"
                                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                            }

                            // You, or the model: a bubble with its time and a copy link.
                            Rectangle {
                                visible: crow.kind === "you" || crow.kind === "said"
                                width: parent.width
                                height: bubbleCol.implicitHeight + root.sz(20)
                                radius: root.sz(10)
                                color: crow.kind === "you" ? Qt.rgba(0.21, 0.94, 0.63, crow.earlier ? 0.04 : 0.07) : cPanel
                                border.color: crow.seq !== 0 && crow.seq === root.agentLit ? cSky
                                            : crow.kind === "you" ? Qt.rgba(0.21, 0.94, 0.63, 0.35) : cLine
                                border.width: crow.seq !== 0 && crow.seq === root.agentLit ? 2 : 1
                                opacity: crow.earlier ? 0.8 : 1
                                Column {
                                    id: bubbleCol
                                    x: root.sz(10); y: root.sz(10); width: parent.width - root.sz(20)
                                    spacing: 4
                                    RowLayout {
                                        width: parent.width
                                        Text {
                                            text: [crow.kind === "you" ? (crow.outside ? crow.by.toUpperCase() : crow.voice ? "YOU 🎤" : "YOU") : "", crow.outside ? "" : crow.by, root.clock(crow.time)].filter(function(x) { return x !== "" }).join("  ·  ")
                                            color: crow.kind === "you" ? cPhosphor : cAsh
                                            font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1
                                            Layout.fillWidth: true
                                        }
                                        Lnk { visible: crow.kind === "said" && root.speakingKey !== root.speakKey(crow.seq)
                                              text: "▶ listen"; base: cSky; font.pixelSize: root.fs(9)
                                              onClicked: Qt.callLater(root.readAloud, crow.seq, crow.text) }
                                        Lnk { text: "copy"; base: cAsh; font.pixelSize: root.fs(9); onClicked: Qt.callLater(root.copyText, crow.text) }
                                    }
                                    // A goal's first turn: which goal, and a way to it.
                                    Row {
                                        visible: crow.kind === "you" && crow.goal !== ""
                                        spacing: root.sz(8)
                                        Text { text: "◆ GOAL"; color: cPhosphor; font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1 }
                                        Text { text: crow.goal || ""; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(10); font.bold: true }
                                        Lnk { text: "open in goals"; base: cAsh; font.pixelSize: root.fs(9); onClicked: Qt.callLater(root.showGoals) }
                                    }
                                    TextEdit {
                                        readonly property bool readingThis: crow.kind === "said" && root.speakingKey !== "" && root.speakingKey === root.speakKey(crow.seq)
                                        width: parent.width
                                        readOnly: true; selectByMouse: true; wrapMode: TextEdit.Wrap
                                        textFormat: TextEdit.RichText
                                        text: readingThis ? root.aloudHtml() : (crow.kind === "said" ? root.mdHtml(crow.text) : root.linkPlain(crow.text))
                                        color: cBone; selectionColor: Qt.rgba(0.21, 0.94, 0.63, 0.35)
                                        font.family: "monospace"; font.pixelSize: root.fs(12)
                                        onLinkActivated: function(link) { root.activateLink(link) }
                                        LinkCursor {}
                                    }
                                }
                            }

                            // A tool it used: the first line of its command, the rest on a click —
                            // a long script filled the screen (2026-10-03).
                            Text {
                                id: toolText
                                property bool expanded: false
                                readonly property bool more: crow.text.indexOf("\n") >= 0 || crow.text.length > 160
                                visible: crow.kind === "tool"
                                width: parent.width
                                text: "▸ " + (expanded ? crow.text : crow.text.split("\n")[0].slice(0, 160) + (more ? "  … (click)" : ""))
                                color: cViolet; font.family: "monospace"; font.pixelSize: root.fs(11)
                                wrapMode: expanded ? Text.Wrap : Text.NoWrap
                                elide: expanded ? Text.ElideNone : Text.ElideRight
                                MouseArea { anchors.fill: parent; enabled: toolText.more; cursorShape: toolText.more ? Qt.PointingHandCursor : Qt.ArrowCursor
                                            onClicked: toolText.expanded = !toolText.expanded }
                            }

                            TextEdit {
                                id: outText
                                property bool expanded: false
                                visible: crow.kind === "output"
                                width: parent.width
                                leftPadding: root.sz(14)
                                readOnly: true; selectByMouse: true; wrapMode: TextEdit.Wrap
                                text: expanded ? crow.text : (crow.text.split("\n")[0].slice(0, 160) + ((crow.text.indexOf("\n") >= 0 || crow.text.length > 160) ? "  … (click)" : ""))
                                color: crow.error ? cRust : cAsh
                                font.family: "monospace"; font.pixelSize: root.fs(10)
                                MouseArea { anchors.fill: parent; acceptedButtons: Qt.LeftButton; propagateComposedEvents: true
                                            onClicked: function(m) { outText.expanded = !outText.expanded; m.accepted = false } }
                            }

                            // A permission prompt: what it would run, in full, above the buttons.
                            Rectangle {
                                visible: crow.kind === "prompt"
                                width: parent.width
                                height: promptCol.implicitHeight + root.sz(24)
                                radius: root.sz(10)
                                color: cPanel
                                border.color: crow.open ? cAmber : cLine
                                Column {
                                    id: promptCol
                                    x: root.sz(12); y: root.sz(12); width: parent.width - root.sz(24)
                                    spacing: 8
                                    RowLayout {
                                        spacing: 8
                                        Pulse { visible: crow.open; tint: cAmber }
                                        Text { text: crow.open ? (crow.tool.toUpperCase() + " WANTS TO RUN") : crow.tool
                                               color: crow.open ? cAmber : cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1 }
                                    }
                                    Rectangle {
                                        width: parent.width
                                        height: cmdText.implicitHeight + root.sz(16)
                                        color: cVoid; radius: 6; border.color: cLine
                                        TextEdit {
                                            id: cmdText
                                            x: root.sz(8); y: root.sz(8); width: parent.width - root.sz(16)
                                            readOnly: true; selectByMouse: true; wrapMode: TextEdit.WrapAnywhere
                                            text: crow.text; color: cChartreuse
                                            font.family: "monospace"; font.pixelSize: root.fs(11)
                                        }
                                    }
                                    Text { visible: crow.description !== "" && crow.description !== crow.text; width: parent.width; wrapMode: Text.Wrap
                                           text: crow.description; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                    RowLayout {
                                        visible: crow.open
                                        spacing: root.sz(16)
                                        Lnk { text: "ALLOW"; font.pixelSize: root.fs(12); onClicked: Qt.callLater(root.answerPrompt, crow.pid, true) }
                                        Lnk { text: "DENY"; base: cRust; font.pixelSize: root.fs(12); onClicked: Qt.callLater(root.answerPrompt, crow.pid, false) }
                                    }
                                    Text { visible: !crow.open; text: crow.answer; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                }
                            }

                            // The model asking something: its questions, the options
                            // to pick, or your own words, then sent together.
                            Rectangle {
                                id: qcard
                                visible: crow.kind === "question"
                                readonly property var questions: crow.kind === "question" && crow.qjson ? JSON.parse(crow.qjson) : []
                                width: parent.width
                                height: visible ? qCol.implicitHeight + root.sz(24) : 0
                                radius: root.sz(10)
                                color: cPanel
                                border.color: crow.open ? cSky : cLine
                                Column {
                                    id: qCol
                                    x: root.sz(12); y: root.sz(12); width: parent.width - root.sz(24)
                                    spacing: 10
                                    RowLayout {
                                        spacing: 8
                                        Pulse { visible: crow.open; tint: cSky }
                                        Text { text: crow.open ? "CLAUDE ASKS" : "CLAUDE ASKED"
                                               color: crow.open ? cSky : cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); font.letterSpacing: 1 }
                                    }
                                    Repeater {
                                        model: qcard.questions
                                        delegate: Column {
                                            id: qq
                                            required property var modelData
                                            width: qCol.width
                                            spacing: 6
                                            Text { visible: !!qq.modelData.header; text: String(qq.modelData.header || "").toUpperCase() + (qq.modelData.multiSelect ? "  ·  pick any" : "")
                                                   color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(9); font.letterSpacing: 1 }
                                            Text { width: parent.width; wrapMode: Text.Wrap; text: qq.modelData.question
                                                   color: cBone; font.family: "monospace"; font.pixelSize: root.fs(12) }
                                            Repeater {
                                                model: crow.open ? (qq.modelData.options || []) : []
                                                delegate: Rectangle {
                                                    id: opt
                                                    required property var modelData
                                                    readonly property bool on: root.isPicked(crow.pid, qq.modelData.question, opt.modelData.label)
                                                    width: qq.width
                                                    height: optCol.implicitHeight + root.sz(14)
                                                    radius: root.sz(8)
                                                    color: on ? Qt.rgba(0.35, 0.66, 1.0, 0.12) : (optMouse.containsMouse ? cVoid : "transparent")
                                                    border.color: on ? cSky : cLine
                                                    Column {
                                                        id: optCol
                                                        x: root.sz(10); y: root.sz(7); width: parent.width - root.sz(20)
                                                        Text { text: opt.modelData.label; color: opt.on ? cSky : cBone; font.family: "monospace"; font.pixelSize: root.fs(12) }
                                                        Text { visible: !!opt.modelData.description; width: parent.width; wrapMode: Text.Wrap
                                                               text: opt.modelData.description || ""; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                                    }
                                                    MouseArea { id: optMouse; anchors.fill: parent; hoverEnabled: true; cursorShape: Qt.PointingHandCursor
                                                                onClicked: root.pickOption(crow.pid, qq.modelData.question, opt.modelData.label, !!qq.modelData.multiSelect) }
                                                }
                                            }
                                            TextField {
                                                id: own
                                                visible: crow.open
                                                width: qq.width
                                                placeholderText: "or in your own words"
                                                placeholderTextColor: cAsh; color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11)
                                                background: Rectangle { color: cVoid; border.color: own.activeFocus ? cSky : cLine; radius: 6 }
                                                text: (root.qTyped[crow.pid] || {})[qq.modelData.question] || ""
                                                onTextEdited: {
                                                    if (text.trim() !== "") {
                                                        var all = Object.assign({}, root.qPicked), mine = Object.assign({}, all[crow.pid] || {})
                                                        delete mine[qq.modelData.question]; all[crow.pid] = mine; root.qPicked = all
                                                    }
                                                    root.typeAnswer(crow.pid, qq.modelData.question, text)
                                                }
                                            }
                                        }
                                    }
                                    RowLayout {
                                        visible: crow.open
                                        spacing: root.sz(16)
                                        Lnk { readonly property bool ready: root.questionAnswers(crow.pid, qcard.questions) !== null
                                              text: "ANSWER"; base: ready ? cSky : cAsh; font.pixelSize: root.fs(12)
                                              onClicked: if (ready) root.answerQuestion(crow.pid, qcard.questions) }
                                        Lnk { text: "DECLINE"; base: cRust; font.pixelSize: root.fs(12); onClicked: Qt.callLater(root.answerPrompt, crow.pid, false) }
                                    }
                                    Text { visible: !crow.open; width: parent.width; wrapMode: Text.Wrap; text: crow.answer; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                }
                            }

                            // A voice note on its way to being a turn: transcribing on
                            // the agent's machine, or failed there and kept to try again.
                            Column {
                                visible: crow.kind === "voicenote"
                                width: parent.width
                                spacing: 4
                                RowLayout {
                                    visible: !crow.error
                                    spacing: 8
                                    Pulse { tint: cSky }
                                    Text { text: "🎤 voice note — transcribing on the agent's machine…"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                                }
                                Text {
                                    visible: crow.error
                                    width: parent.width; wrapMode: Text.Wrap
                                    text: "🎤 the voice note could not be transcribed: " + crow.text
                                    color: cRust; font.family: "monospace"; font.pixelSize: root.fs(11)
                                }
                                Lnk { visible: crow.error; text: "transcribe again"; base: cSky; font.pixelSize: root.fs(10)
                                      onClicked: Qt.callLater(root.retryVoice, crow.pid) }
                            }

                            Text {
                                visible: crow.kind === "note"
                                text: "— " + crow.text + (crow.time ? "  ·  " + root.clock(crow.time) : "")
                                color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10)
                            }
                        }
                    }
                }

                FileDialog {
                    id: attachDialog
                    title: "Send a file to the agent"
                    onAccepted: root.attachFile(selectedFile)
                }

                // What goes with the next message, and what is still on its way.
                Flow {
                    visible: !root.agentCreating && root.agentOpen !== null && (root.agentAttached.length > 0 || root.agentSending !== "" || root.agentTranscribing)
                    Layout.fillWidth: true
                    spacing: root.sz(8)
                    Repeater {
                        model: root.agentAttached
                        delegate: Rectangle {
                            id: chip
                            required property string modelData
                            height: chipText.implicitHeight + root.sz(10)
                            width: chipText.implicitWidth + root.sz(20)
                            radius: height / 2; color: "transparent"; border.color: cSky
                            Text {
                                id: chipText
                                anchors.centerIn: parent
                                text: "📎 " + root.attachedName(chip.modelData) + "  ×"
                                color: cSky; font.family: "monospace"; font.pixelSize: root.fs(10)
                            }
                            MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor
                                        onClicked: root.agentAttached = root.agentAttached.filter(function(x) { return x !== chip.modelData }) }
                        }
                    }
                    RowLayout {
                        visible: root.agentSending !== ""
                        Pulse { tint: cSky }
                        Text { text: "sending " + root.agentSending + "…"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                    }
                    RowLayout {
                        visible: root.agentTranscribing
                        Pulse { tint: cSky }
                        Text { text: "transcribing on " + (root.agentOpen ? root.agentOpen.name : "") + "…"; color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                    }
                }

                // Reading this session aloud: the controls stay here, in reach
                // however far the reply being read is scrolled (the phone's
                // ReadingBar); "show" brings it back.
                Rectangle {
                    readonly property bool on: root.aloud !== null && root.agentOpen !== null
                                                && root.speakingKey.indexOf(root.agentOpen.address + "/" + root.agentOpen.session + "/") === 0
                    visible: on
                    Layout.fillWidth: true
                    implicitHeight: barRow.implicitHeight + root.sz(8)
                    color: cPanel; radius: root.sz(8); border.color: Qt.rgba(0.35, 0.66, 1.0, 0.4)
                    RowLayout {
                        id: barRow
                        anchors.left: parent.left; anchors.right: parent.right; anchors.verticalCenter: parent.verticalCenter
                        anchors.leftMargin: root.sz(8); anchors.rightMargin: root.sz(8)
                        Pulse { tint: root.aloud && root.aloud.paused ? cAsh : cSky }
                        Text { text: root.aloud ? (root.aloud.index + 1) + " / " + root.aloud.sentences.length : ""
                               color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10) }
                        Lnk { text: "show"; base: cAsh; font.pixelSize: root.fs(10); onClicked: Qt.callLater(root.showReading) }
                        Item { Layout.fillWidth: true }
                        Lnk { text: "⏮"; base: cBone; font.pixelSize: root.fs(11); onClicked: Qt.callLater(root.skipReading, -1) }
                        Lnk { text: root.aloud && root.aloud.paused ? "▶ resume" : "⏸ pause"; base: cSky; font.pixelSize: root.fs(11)
                              onClicked: Qt.callLater(root.aloud && root.aloud.paused ? root.resumeReading : root.pauseReading) }
                        Lnk { text: "⏭"; base: cBone; font.pixelSize: root.fs(11); onClicked: Qt.callLater(root.skipReading, 1) }
                        Lnk { text: "■"; base: cRust; font.pixelSize: root.fs(11); onClicked: Qt.callLater(root.stopReading) }
                    }
                }

                // Composer: Enter sends, Shift+Enter is a new line.
                RowLayout {
                    visible: !root.agentCreating && root.agentOpen !== null
                    Layout.fillWidth: true
                    spacing: root.sz(10)
                    Lnk { text: "📎"; font.pixelSize: root.fs(16); onClicked: attachDialog.open() }
                    Item {
                        width: root.sz(26); height: root.sz(26)
                        Pulse { anchors.centerIn: parent; visible: root.agentRecording; tint: cRust; width: root.sz(18) }
                        Text {
                            anchors.centerIn: parent
                            text: root.agentRecording ? "■" : "🎤"
                            color: root.agentRecording ? cBone : (root.agentTranscribing ? cAsh : cPhosphor)
                            font.pixelSize: root.fs(root.agentRecording ? 11 : 16)
                        }
                        MouseArea { anchors.fill: parent; cursorShape: Qt.PointingHandCursor; onClicked: root.toggleRecording() }
                    }
                    ScrollView {
                        Layout.fillWidth: true
                        Layout.preferredHeight: Math.min(root.sz(140), Math.max(root.sz(40), composer.implicitHeight))
                        TextArea {
                            id: composer
                            objectName: "composer"
                            onTextChanged: if (root.agentOpen) root.keepDraft()
                            placeholderText: "message — Enter sends, Shift+Enter for a new line"
                            placeholderTextColor: cAsh
                            wrapMode: TextArea.Wrap
                            color: cBone
                            font.family: "monospace"; font.pixelSize: root.fs(12)
                            background: Rectangle { color: cPanel; radius: root.sz(10); border.color: composer.activeFocus ? cPhosphor : cLine }
                            // An image on the clipboard goes to the agent like a
                            // file; anything else pastes as usual.
                            Keys.onPressed: function(ev) {
                                if (!ev.matches(StandardKey.Paste) || !root.agentOpen) return
                                var r = root.unwrap(root.callCore("agentPaste", [root.agentOpen.address, root.agentOpen.session]))
                                if (r && r.file) { ev.accepted = true; root.agentAttached = root.agentAttached.concat([r.file]) }
                                else if (r && r.error) { root.said = r.detail || r.error; root.saidBad = true }
                            }
                            Keys.onReturnPressed: function(ev) {
                                if (ev.modifiers & Qt.ShiftModifier) { ev.accepted = false; return }
                                if (root.sendToAgent(composer.text)) composer.text = ""
                            }
                        }
                    }
                    // With nothing written and the agent done, a one-click yes
                    // to "shall I go ahead?" (the phone's 👍). Not while it
                    // works, where it would approve something not yet asked.
                    Lnk {
                        visible: composer.text.trim() === "" && root.agentAttached.length === 0 && !root.agentWorking
                        text: "👍"; font.pixelSize: root.fs(16)
                        onClicked: root.sendToAgent("👍 Go ahead.")
                    }
                    // The same words as a goal of the owner's (ADR-096): tracked,
                    // with every task it leads to linked to it.
                    Lnk {
                        objectName: "sendAsGoal"
                        visible: composer.text.trim() !== "" && root.agentAttached.length === 0
                        text: "AS GOAL"; font.pixelSize: root.fs(11); base: cAmber
                        tip: "Send as a goal: tracked in goals, with every task it leads to"
                        onClicked: if (root.sendAsGoal(composer.text)) composer.text = ""
                    }
                    Lnk {
                        // While it works, what a send does: steer (↪) or queue (⏸).
                        text: root.agentWorking && root.whileWorkingNow === "steer" ? "SEND ↪"
                            : root.agentWorking && root.whileWorkingNow === "queue" ? "SEND ⏸" : "SEND"
                        font.pixelSize: root.fs(12)
                        base: (composer.text.trim() !== "" || root.agentAttached.length > 0) ? cPhosphor : cAsh
                        onClicked: if (root.sendToAgent(composer.text)) composer.text = ""
                    }
                }
            }
        }
    }

    // An app's request for AI (ADR-084), over everything while it waits: who
    // asks and for what, which machine and agent, where the text will go.
    Rectangle {
        anchors.fill: parent
        z: 200
        visible: root.aiState !== ""
        color: Qt.rgba(0.03, 0.035, 0.045, 0.94)
        MouseArea { anchors.fill: parent }
        Rectangle {
            anchors.centerIn: parent
            width: Math.min(parent.width - root.sz(40), root.sz(760))
            height: Math.min(parent.height - root.sz(40), aiCol.implicitHeight + root.sz(40))
            color: cPanel; border.color: cLine; radius: root.sz(4)
            Flickable {
                anchors.fill: parent; anchors.margins: root.sz(20)
                contentHeight: aiCol.implicitHeight; clip: true
                ColumnLayout {
                    id: aiCol
                    width: parent.width
                    spacing: root.sz(12)
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap; textFormat: Text.PlainText
                        color: cBone; font.family: "monospace"; font.pixelSize: root.fs(14); font.bold: true
                        text: root.aiFrom + (root.aiIntent === "ai.session" ? " wants to chat with one of your agents"
                                                                             : " asks one of your agents")
                    }
                    Text {
                        Layout.fillWidth: true; wrapMode: Text.Wrap; textFormat: Text.PlainText
                        color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(11)
                        visible: text !== ""
                        text: {
                            var p = root.aiParams || {}
                            if (root.aiIntent === "ai.session")
                                return "About “" + String(p.title || "") + "”" + (p.purpose ? ": " + p.purpose : "")
                            if (root.aiIntent === "ai.ask") return String(p.prompt || "").substring(0, 400)
                            var ms = p.messages || []
                            return ms.length ? String(ms[ms.length - 1].content || "").substring(0, 400) : ""
                        }
                    }

                    // Choosing: the machine, then the agent.
                    ColumnLayout {
                        Layout.fillWidth: true; spacing: root.sz(8)
                        visible: root.aiState === "ask"
                        Text { color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); text: "MACHINE" }
                        Text {
                            visible: root.agentHosts.length === 0
                            Layout.fillWidth: true; wrapMode: Text.Wrap; color: cAmber
                            font.family: "monospace"; font.pixelSize: root.fs(11)
                            text: "No agents found yet. Is shrooms-agent running on this machine?"
                        }
                        Flow {
                            Layout.fillWidth: true; spacing: root.sz(14)
                            Repeater {
                                model: root.aiHosts()
                                Lnk {
                                    required property var modelData
                                    text: modelData.name
                                    base: root.aiHost && root.aiHost.name === modelData.name ? cPhosphor
                                          : root.hostReachable(modelData) ? cAsh : cLine
                                    onClicked: { root.aiHostPicked = true; root.aiChooseHost(modelData) }
                                }
                            }
                        }
                        Text {
                            visible: root.aiHostDown !== ""
                            Layout.fillWidth: true; wrapMode: Text.Wrap; textFormat: Text.PlainText; color: cRust
                            font.family: "monospace"; font.pixelSize: root.fs(11)
                            text: "Can't reach " + (root.aiHost ? root.aiHost.name : "it") + " from here right now ("
                                  + root.aiHostDown + "). Pick another machine."
                        }
                        Text { color: cAsh; font.family: "monospace"; font.pixelSize: root.fs(10); text: "AGENT"; visible: !!root.aiHost && root.aiHostDown === "" }
                        Lnk {
                            visible: root.aiHostDown === "" && !!(root.aiHostCage && root.aiHostCage.sealed)
                            text: (root.aiPick === "sealed" ? "● " : "○ ") + "A new sealed agent (recommended)"
                            base: root.aiPick === "sealed" ? cPhosphor : cBone
                            onClicked: root.aiPick = "sealed"
                        }
                        Text {
                            visible: !!root.aiHost && root.aiHostDown === "" && !(root.aiHostCage && root.aiHostCage.sealed)
                            Layout.fillWidth: true; wrapMode: Text.Wrap; color: cAsh
                            font.family: "monospace"; font.pixelSize: root.fs(10)
                            text: "No sealed agent on this machine (it needs podman and the sealed token): pick one of its sessions."
                        }
                        Repeater {
                            model: root.aiHost && root.aiHostDown === "" ? (root.aiHost.sessions || []) : []
                            Lnk {
                                required property var modelData
                                text: (root.aiPick === modelData.name ? "● " : "○ ") + modelData.name
                                      + (modelData.harness && modelData.harness !== "claude" ? "  (" + modelData.harness + ")" : "")
                                base: root.aiPick === modelData.name ? cPhosphor : cBone
                                onClicked: root.aiPick = modelData.name
                            }
                        }
                        Text {
                            Layout.fillWidth: true; wrapMode: Text.Wrap; textFormat: Text.PlainText
                            font.family: "monospace"; font.pixelSize: root.fs(11)
                            visible: root.aiPick !== ""
                            color: root.aiPick === "sealed" ? cAsh : cAmber
                            text: {
                                var where = root.aiHost ? root.aiHost.name : ""
                                var base = "What " + root.aiFrom + " sends goes to " + root.aiPickName() + " on " + where
                                    + ", and from it to its model's provider (for Claude a cloud service: privacy standard). "
                                    + "It may search the web with parts of it."
                                if (root.aiPick === "sealed")
                                    return base + " A sealed agent has the internet and nothing of this machine's; it is made for this and deleted after."
                                return base + " This session can use what its machine lets it: its files, tools and logins. "
                                    + "A document can carry instructions; only pick a session you would let read it."
                            }
                        }
                        RowLayout {
                            spacing: root.sz(24)
                            Lnk { text: "DECLINE"; base: cRust; onClicked: root.aiDecline() }
                            Lnk {
                                text: "ALLOW"
                                base: root.aiPick !== "" && root.aiHostDown === "" ? cPhosphor : cLine
                                onClicked: if (root.aiPick !== "" && root.aiHostDown === "") root.aiAllow()
                            }
                        }
                    }

                    // Working: what the agent writes, as it writes it.
                    ColumnLayout {
                        Layout.fillWidth: true; spacing: root.sz(8)
                        visible: root.aiState === "working"
                        Text {
                            Layout.fillWidth: true; wrapMode: Text.Wrap; textFormat: Text.PlainText
                            color: cBone; font.family: "monospace"; font.pixelSize: root.fs(11)
                            text: root.aiStream !== "" ? root.aiStream : "Waiting for the agent..."
                        }
                        Lnk { text: "CANCEL"; base: cRust; onClicked: root.aiDecline() }
                    }

                    ColumnLayout {
                        Layout.fillWidth: true; spacing: root.sz(8)
                        visible: root.aiState === "error"
                        Text {
                            Layout.fillWidth: true; wrapMode: Text.Wrap; textFormat: Text.PlainText
                            color: cRust; font.family: "monospace"; font.pixelSize: root.fs(11)
                            text: "It did not work: " + root.aiError
                        }
                        Lnk { text: "CLOSE"; base: cBone; onClicked: root.aiState = "" }
                    }
                }
            }
        }
    }
}
