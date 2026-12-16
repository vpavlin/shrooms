#include "shrooms_agents_core_impl.h"
#include "bundled_agent.h"
#include "doc_chat.h"
#include "shrooms_agents.h"

#include <nlohmann/json.hpp>
#include "logos_sdk.h"

#include <cctype>
#include <cerrno>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <map>
#include <sstream>
#include <string>
#include <vector>

namespace {

std::string jsonEscape(const std::string& s)
{
    std::string out;
    out.reserve(s.size() + 8);
    for (char c : s) {
        switch (c) {
        case '"':  out += "\\\""; break;
        case '\\': out += "\\\\"; break;
        case '\n': out += "\\n";  break;
        case '\r': out += "\\r";  break;
        case '\t': out += "\\t";  break;
        case '\b': out += "\\b";  break;
        case '\f': out += "\\f";  break;
        default:
            if (static_cast<unsigned char>(c) < 0x20) {
                // Every remaining control character has to go out as \uXXXX;
                // JSON forbids them raw inside a string. The value is widened
                // through unsigned char because char is signed on the targets
                // this builds for, and passing it straight to a %x conversion
                // is undefined behaviour the moment the byte has its top bit
                // set.
                char buf[7];
                std::snprintf(buf, sizeof(buf), "\\u%04x",
                              static_cast<unsigned>(static_cast<unsigned char>(c)));
                out += buf;
            } else {
                // Bytes at 0x80 and above are passed through untouched, which
                // is what keeps a name like "Küche" arriving as itself: the
                // input is already UTF-8 and JSON strings are UTF-8, so
                // escaping them would only mangle what is correct.
                out += c;
            }
        }
    }
    return out;
}

/**
 * One JSON string literal, quotes included.
 *
 * Every body below is assembled by concatenation, and a bare jsonEscape() call
 * in the middle of one looks exactly like a correctly quoted value while
 * producing an unquoted one. Making the quotes part of the helper removes the
 * chance to get that wrong.
 */
std::string jsonString(const std::string& s)
{
    return "\"" + jsonEscape(s) + "\"";
}

std::string errorJson(const std::string& what, const std::string& detail)
{
    return "{\"error\":\"" + jsonEscape(what) + "\",\"detail\":\"" +
           jsonEscape(detail) + "\"}";
}

/**
 * The view's preferences: ~/.config/shrooms/agents.conf since the split from
 * shrooms_core (ADR-084), which kept them for both views in view.conf. Under
 * XDG config: they belong to the person at the window, not to any node.
 */
std::string prefDir()
{
    const char* xdg = std::getenv("XDG_CONFIG_HOME");
    std::string base;
    if (xdg && *xdg) {
        base = xdg;
    } else {
        const char* home = std::getenv("HOME");
        if (!home || !*home) return "";
        base = std::string(home) + "/.config";
    }
    return base + "/shrooms";
}

std::string prefPath()
{
    std::string dir = prefDir();
    if (dir.empty()) return "";
    // Best effort: a preference that cannot be saved fails at the write.
    agents::makeDirs(dir);
    return dir + "/agents.conf";
}

/** Keys are written by this view, so anything unexpected is a bug, not input. */
bool validKey(const std::string& k)
{
    if (k.empty() || k.size() > 64) return false;
    for (char c : k) {
        if (!std::isalnum(static_cast<unsigned char>(c)) &&
            c != '_' && c != '.' && c != '-') {
            return false;
        }
    }
    return true;
}

std::map<std::string, std::string> readPrefsFrom(const std::string& path)
{
    std::map<std::string, std::string> out;
    if (path.empty()) return out;
    std::ifstream f(path);
    std::string line;
    while (std::getline(f, line)) {
        const auto eq = line.find('=');
        if (eq == std::string::npos) continue;
        const std::string k = line.substr(0, eq);
        if (!validKey(k)) continue;
        out[k] = line.substr(eq + 1);
    }
    return out;
}

std::map<std::string, std::string> readPrefs()
{
    return readPrefsFrom(prefPath());
}

docchat::Provider& provider()
{
    static docchat::Provider p;
    return p;
}

// Nothing may leave a module method as an exception: the host would go with it.
template <typename F>
std::string guarded(F f)
{
    try {
        return f();
    } catch (const std::exception& e) {
        return errorJson("internal error", e.what());
    }
}

} // namespace

std::string ShroomsAgentsCoreImpl::getPref(const std::string& key)
{
    if (!validKey(key)) return "";
    const auto prefs = readPrefs();
    auto it = prefs.find(key);
    if (it != prefs.end()) return it->second;
    // Set before the split, in the file shrooms_core kept for both views.
    std::string dir = prefDir();
    if (dir.empty()) return "";
    const auto old = readPrefsFrom(dir + "/view.conf");
    it = old.find(key);
    return it == old.end() ? std::string() : it->second;
}

std::string ShroomsAgentsCoreImpl::setPref(const std::string& key, const std::string& value)
{
    if (!validKey(key)) {
        return errorJson("that is not a preference key", key);
    }
    // A newline in a value would write a line this cannot read back, so it is
    // refused rather than mangled — no preference here is meant to contain one.
    if (value.find('\n') != std::string::npos || value.find('\r') != std::string::npos) {
        return errorJson("a preference cannot contain a line break", key);
    }

    auto prefs = readPrefs();
    if (value.empty()) {
        prefs.erase(key);
    } else {
        prefs[key] = value;
    }

    const std::string path = prefPath();
    if (path.empty()) {
        return errorJson("no writable config directory", "neither XDG_CONFIG_HOME nor HOME is set");
    }
    // Written whole and renamed into place: a half-written file would be read
    // back as a set of preferences somebody never chose.
    const std::string tmp = path + ".tmp";
    {
        std::ofstream f(tmp, std::ios::trunc);
        if (!f) {
            return errorJson("cannot write preferences", tmp);
        }
        for (const auto& kv : prefs) {
            f << kv.first << "=" << kv.second << "\n";
        }
        if (!f) {
            return errorJson("cannot write preferences", tmp);
        }
    }
    if (std::rename(tmp.c_str(), path.c_str()) != 0) {
        return errorJson("cannot save preferences", std::strerror(errno));
    }
    return "{\"result\":\"saved\"}";
}

std::string ShroomsAgentsCoreImpl::agentPeers()
{
    std::string out, err;
    if (!agents::request(agents::kLocal, "GET", "/v1/peers", "", 5, out, err)) return errorJson("agent", err);
    return out;
}

std::string ShroomsAgentsCoreImpl::aiGateway()
{
    std::string out, err;
    if (!agents::request(agents::kLocal, "GET", "/v1/llm/basecamp", "", 5, out, err)) return errorJson("agent", err);
    return out;
}

std::string ShroomsAgentsCoreImpl::aiGatewayConnect()
{
    // AI Gateway gives each app a token of its own, once the person allows it
    // in AI Gateway's view; until then it answers needs_approval and the
    // view says where to approve. Requests count against this app there.
    logos::CallError cerr;
    nlohmann::json ep = modules().dynamic("ai_gateway_core").invoke(
        "localEndpoint",
        nlohmann::json::array({"Shrooms Agents runs coding agents on this machine, in cages, on models you route through AI Gateway."}),
        &cerr, 15000);
    if (!cerr.code.empty()) {
        std::string why = cerr.code == "object_unavailable" ? "AI Gateway is not installed or not running" : cerr.code + ": " + cerr.message;
        return nlohmann::json{{"ok", false}, {"code", "unavailable"}, {"error", why}}.dump();
    }
    // The answer may come as a JSON string rather than an object.
    for (int i = 0; i < 2 && ep.is_string(); i++) ep = nlohmann::json::parse(ep.get<std::string>(), nullptr, false);
    if (!ep.is_object()) return nlohmann::json{{"ok", false}, {"code", "bad_answer"}, {"error", "AI Gateway's answer was not one"}}.dump();
    if (!ep.value("ok", false)) {
        return nlohmann::json{{"ok", false}, {"code", ep.value("code", "")}, {"error", ep.value("error", "")}}.dump();
    }
    const std::string body = nlohmann::json{{"base", ep.value("url", "")}, {"token", ep.value("token", "")}}.dump();
    std::string out, err;
    if (!agents::request(agents::kLocal, "PUT", "/v1/llm/basecamp", body, 20, out, err)) return errorJson("agent", err);
    return out;
}

std::string ShroomsAgentsCoreImpl::aiGatewayDisconnect()
{
    std::string out, err;
    if (!agents::request(agents::kLocal, "DELETE", "/v1/llm/basecamp", "", 5, out, err)) return errorJson("agent", err);
    return "{\"set\":false}";
}

std::string ShroomsAgentsCoreImpl::aiOpen(const std::string& address, const std::string& session,
                                          const std::string& optionsJson)
{
    return guarded([&] { return provider().open(address, session, optionsJson); });
}

std::string ShroomsAgentsCoreImpl::sessionChat(const std::string& sessionId, const std::string& turnJson)
{
    return guarded([&] { return provider().chat(sessionId, turnJson); });
}

std::string ShroomsAgentsCoreImpl::job(const std::string& jobId)
{
    return guarded([&] { return provider().job(jobId); });
}

std::string ShroomsAgentsCoreImpl::jobDelta(const std::string& jobId, const std::string& since)
{
    return guarded([&] { return provider().jobDelta(jobId, since); });
}

std::string ShroomsAgentsCoreImpl::cancel(const std::string& jobId)
{
    return guarded([&] { return provider().cancel(jobId); });
}

std::string ShroomsAgentsCoreImpl::closeSession(const std::string& sessionId)
{
    return guarded([&] { return provider().close(sessionId); });
}

// --- agents ------------------------------------------------------------------
//
// The hub lives here rather than as a member: the module glue reads the class
// declaration, and it has no reason to see the threads behind these methods.

namespace {

agents::Hub& hub()
{
    static agents::Hub h;
    return h;
}

bool safeSession(const std::string& s)
{
    if (s.empty() || s.size() > 64) return false;
    for (unsigned char c : s) {
        if (!std::isalnum(c) && c != '.' && c != '_' && c != '-') return false;
    }
    return true;
}

}  // namespace

std::string ShroomsAgentsCoreImpl::agentsFind(const std::string& peers)
{
    hub().find(peers);
    return hub().found();
}

std::string ShroomsAgentsCoreImpl::agentsFindSince(const std::string& peers, const std::string& since)
{
    hub().find(peers);
    // since is "HOSTS/TASKS", the two generations the view has. The hosts
    // and the tasks go separately, each only when it changed: while a
    // session works its hosts change every few seconds, and the tasks, far
    // the larger, seldom. The generations first: a change between these
    // reads and the lists is seen next time.
    std::string gen = std::to_string(hub().foundGeneration());
    std::string tgen = std::to_string(hub().tasksGeneration());
    auto slash = since.find('/');
    std::string sinceHosts = since.substr(0, slash);
    std::string sinceTasks = slash == std::string::npos ? "" : since.substr(slash + 1);
    std::string out = "{\"gen\":" + gen + ",\"tgen\":" + tgen;
    out += gen == sinceHosts ? ",\"same\":true" : ",\"hosts\":" + hub().foundHosts();
    if (tgen != sinceTasks) out += ",\"tasks\":" + hub().foundTasks();
    return out + "}";
}

std::string ShroomsAgentsCoreImpl::agentWatch(const std::string& address, const std::string& session, const std::string& tail)
{
    if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
    if (!safeSession(session)) return errorJson("not a session name", session);
    hub().watch(address, session, std::atoi(tail.c_str()));
    // "events": this core tells the view when something changes (agentChanged).
    return "{\"ok\":true,\"events\":true}";
}

std::string ShroomsAgentsCoreImpl::agentEvents(const std::string& after)
{
    return hub().events(std::atoll(after.c_str()));
}

std::string ShroomsAgentsCoreImpl::agentGet(const std::string& address, const std::string& path)
{
    if (!agents::safePath(path)) return errorJson("not an agent path", path);
    std::string out, err;
    if (!agents::request(address, "GET", path, "", 5, out, err)) return errorJson("agent", err);
    return out;
}

std::string ShroomsAgentsCoreImpl::agentPost(const std::string& address, const std::string& path, const std::string& body)
{
    if (!agents::safePath(path)) return errorJson("not an agent path", path);
    std::string out, err;
    if (!agents::request(address, "POST", path, body, 8, out, err)) return errorJson("agent", err);
    return out.empty() ? "{\"ok\":true}" : out;
}

std::string ShroomsAgentsCoreImpl::agentUpload(const std::string& address, const std::string& session, const std::string& localPath)
{
    if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
    if (!safeSession(session)) return errorJson("not a session name", session);
    return "{\"job\":" + std::to_string(hub().upload(address, session, localPath)) + "}";
}

std::string ShroomsAgentsCoreImpl::agentVoice(const std::string& action)
{
    if (action == "setup") hub().voiceSetup();
    else if (action == "remove") hub().voiceRemove();
    else if (action != "state") return errorJson("unknown action", action);
    return hub().voiceState();
}

std::string ShroomsAgentsCoreImpl::agentSpeak(const std::string& action, const std::string& text, const std::string& lang)
{
    if (action == "say") {
        if (text.size() > 200 * 1024) return errorJson("too long to read", std::to_string(text.size()) + " bytes");
        std::string why = hub().speak(text, lang == "cs");
        return why.empty() ? "{\"ok\":true}" : errorJson("cannot read it aloud", why);
    }
    if (action == "stop") {
        hub().speakStop();
        return "{\"ok\":true}";
    }
    if (action != "state") return errorJson("unknown action", action);
    std::string engine;
    bool on = hub().speaking(engine);
    return std::string("{\"speaking\":") + (on ? "true" : "false") + ",\"engine\":\"" + jsonEscape(engine) + "\"}";
}

std::string ShroomsAgentsCoreImpl::agentRecord(const std::string& action, const std::string& address, const std::string& session, const std::string& lang)
{
    if (action == "start") {
        std::string why = hub().recordStart();
        return why.empty() ? "{\"ok\":true}" : errorJson("cannot record", why);
    }
    if (action == "cancel") {
        hub().recordCancel();
        return "{\"ok\":true}";
    }
    if (action == "send") {
        // The recording as a voice note: queued, sent, transcribed on the
        // agent's machine and sent as the turn — nothing comes back here.
        if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
        if (!safeSession(session)) return errorJson("not a session name", session);
        std::string err;
        std::string id = hub().recordSend(address, session, err);
        if (id.empty()) return errorJson("cannot send it", err);
        return "{\"id\":\"" + id + "\"}";
    }
    if (action != "stop") return errorJson("unknown action", action);
    if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
    if (!safeSession(session)) return errorJson("not a session name", session);
    std::string err;
    long id = hub().recordStop(address, session, lang.empty() ? "auto" : lang, err);
    if (id < 0) return errorJson("cannot stop", err);
    return "{\"job\":" + std::to_string(id) + "}";
}

std::string ShroomsAgentsCoreImpl::agentJobs()
{
    return hub().jobs();
}

std::string ShroomsAgentsCoreImpl::agentQueue(const std::string& address, const std::string& session, const std::string& text)
{
    if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
    if (!safeSession(session)) return errorJson("not a session name", session);
    if (text.find_first_not_of(" \t\r\n") == std::string::npos) return errorJson("an empty message", "");
    return "{\"id\":\"" + hub().queueText(address, session, text) + "\"}";
}

namespace {
std::vector<std::string> lines(const std::string& s)
{
    std::vector<std::string> out;
    std::stringstream in(s);
    std::string l;
    while (std::getline(in, l))
        if (!l.empty()) out.push_back(l);
    return out;
}
}  // namespace

std::string ShroomsAgentsCoreImpl::agentQueueFiles(const std::string& address, const std::string& session,
                                             const std::string& text, const std::string& files)
{
    if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
    if (!safeSession(session)) return errorJson("not a session name", session);
    auto fs = lines(files);
    if (fs.empty() && text.find_first_not_of(" \t\r\n") == std::string::npos) return errorJson("an empty message", "");
    // Only what agentKeep or agentPaste kept: a view names no other file.
    std::string dir = hub().keptDir() + "/";
    for (const auto& f : fs)
        if (f.compare(0, dir.size(), dir) != 0 || f.find("/..") != std::string::npos) return errorJson("not a kept file", f);
    return "{\"id\":\"" + hub().queueText(address, session, text, fs) + "\"}";
}

std::string ShroomsAgentsCoreImpl::agentKeep(const std::string& localPath)
{
    std::string err;
    std::string file = hub().keepFile(localPath, err);
    if (file.empty()) return errorJson("cannot attach it", err);
    return "{\"file\":" + jsonString(file) + "}";
}

std::string ShroomsAgentsCoreImpl::agentGather(const std::string& addresses, const std::string& path)
{
    if (!agents::safePath(path)) return errorJson("not an agent path", path);
    auto as = lines(addresses);
    for (const auto& a : as)
        if (!agents::isAgentAddress(a)) return errorJson("not an agent address", a);
    return "{\"gather\":" + std::to_string(hub().gather(as, path)) + "}";
}

std::string ShroomsAgentsCoreImpl::agentGathered()
{
    return hub().gathered();
}

std::string ShroomsAgentsCoreImpl::agentOutbox()
{
    return hub().outbox();
}

std::string ShroomsAgentsCoreImpl::agentUnqueue(const std::string& id)
{
    return hub().unqueue(id) ? "{\"ok\":true}" : errorJson("not queued", id);
}

std::string ShroomsAgentsCoreImpl::agentSearch(const std::string& address, const std::string& session, const std::string& query)
{
    if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
    if (!safeSession(session)) return errorJson("not a session name", session);
    return "{\"search\":" + std::to_string(hub().search(address, session, query)) + "}";
}

std::string ShroomsAgentsCoreImpl::agentSearched()
{
    return hub().searched();
}

std::string ShroomsAgentsCoreImpl::agentOpenUrl(const std::string& url)
{
    std::string err;
    if (!hub().openUrl(url, err)) return errorJson("cannot open it", err);
    return "{\"ok\":true}";
}

std::string ShroomsAgentsCoreImpl::agentPaste(const std::string&, const std::string&)
{
    std::string err;
    std::string file = hub().pasteImage(err);
    if (!err.empty()) return errorJson("cannot paste", err);
    if (file.empty()) return "{\"none\":true}";
    return "{\"file\":" + jsonString(file) + "}";
}

std::string ShroomsAgentsCoreImpl::agentMoveKept(const std::string& address, const std::string& from, const std::string& to)
{
    if (!agents::isAgentAddress(address)) return errorJson("not an agent address", address);
    if (!safeSession(from) || !safeSession(to)) return errorJson("not a session name", from + " → " + to);
    hub().renamed(address, from, to);
    return "{\"ok\":true}";
}

std::string ShroomsAgentsCoreImpl::agentDelete(const std::string& address, const std::string& path)
{
    if (!agents::safePath(path)) return errorJson("not an agent path", path);
    std::string out, err;
    if (!agents::request(address, "DELETE", path, "", 8, out, err)) return errorJson("agent", err);
    const std::string sessions = "/v1/sessions/";
    if (path.compare(0, sessions.size(), sessions) == 0 && path.find('/', sessions.size()) == std::string::npos) {
        agents::Hub::forgetHistory(address, path.substr(sessions.size()));
    }
    return "{\"ok\":true}";
}

void ShroomsAgentsCoreImpl::onContextReady()
{
    // Set once, before any of the hub's threads runs: they only read it.
    hub().onChange = [this](const std::string& what) { agentChanged(what); };
    // The agent this core ships, unless one already answers (ADR-094): a
    // machine with only Basecamp has agents with nothing else installed.
    agents::bundledAgent().start();
}
