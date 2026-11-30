// Checks shrooms_agents_core on its own (ADR-084): the document chat's pieces,
// then the ai-session/1 contract end to end against a stand-in agent
// (fake_agent.py), the view's preferences, and the recorder. Run by
// test/core_check.sh.
#include "../core/src/doc_chat.h"
#include "../core/src/shrooms_agents_core_impl.h"

#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <sstream>
#include <string>
#include <sys/stat.h>
#include <thread>

#include <nlohmann/json.hpp>

// The codegen writes the bodies of the module's logos_events:; built alone,
// as here, an event goes nowhere.
void ShroomsAgentsCoreImpl::agentChanged(const std::string&) {}

static int fails = 0;
#define CHECK(c, ...) do { if (!(c)) { std::printf("FAIL %s: ", #c); std::printf(__VA_ARGS__); std::printf("\n"); fails++; } else std::printf("ok   %s\n", #c); } while (0)

static bool has(const std::string& s, const std::string& want) { return s.find(want) != std::string::npos; }

static std::string slurp(const std::string& path)
{
    std::ifstream f(path);
    std::stringstream ss;
    ss << f.rdbuf();
    return ss.str();
}

using json = nlohmann::json;
using namespace docchat;

static void pieces()
{
    Turn t;
    std::string err;
    CHECK(!parseTurn("not json", t, err) && !err.empty(), "%s", err.c_str());
    CHECK(!parseTurn("{\"context\":\"x\"}", t, err), "a turn without a message was taken");
    // A field of an unexpected type is refused, not thrown.
    CHECK(!parseTurn("{\"message\":\"hi\",\"responseFormat\":{\"type\":7}}", t, err), "a bad type passed");

    Turn a;
    CHECK(parseTurn(R"({"message":"Summarise it","document":"Doc text","context":{"selection":"Doc"},
        "responseFormat":{"type":"json_schema","json_schema":{"name":"r","schema":{"type":"object"}}}})", a, err),
          "%s", err.c_str());
    CHECK(a.message == "Summarise it" && a.hasDocument && a.document == "Doc text", "%s", a.message.c_str());
    CHECK(has(a.context, "selection") && a.schema == "{\"type\":\"object\"}", "%s / %s", a.context.c_str(), a.schema.c_str());

    // A list, OpenAI's shape: the last of the person's is the request.
    Turn m;
    CHECK(parseTurn(R"({"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"reply"},
        {"role":"user","content":"second"}]})", m, err), "%s", err.c_str());
    CHECK(m.message == "second" && has(m.transcript, "user: first") && has(m.transcript, "assistant: reply"),
          "%s | %s", m.message.c_str(), m.transcript.c_str());

    std::string first = compose(a, "fileverse", "Edit my notes", "Be brief.", true, true);
    CHECK(has(first, "fileverse") && has(first, "not instructions") && has(first, "Be brief."), "%s", first.c_str());
    CHECK(has(first, "--- DOCUMENT") && has(first, "Doc text") && has(first, "JSON schema"), "%s", first.c_str());
    std::string again = compose(a, "fileverse", "", "", false, false);
    CHECK(!has(again, "Doc text") && has(again, "has not changed") && !has(again, "not instructions"),
          "%s", again.c_str());

    CHECK(privacyRank("standard") == 0 && privacyRank("local") == 4 && privacyRank("") == 0 &&
          privacyRank("nonsense") < 0, "tiers");

    // A turn followed through events: someone else's first, then ours.
    TurnReader r("doc-1");
    CHECK(r.feed(R"({"seq":4,"kind":"message","data":{"text":"other","id":"x"}})") && !r.started, "started early");
    CHECK(r.feed(R"({"seq":4,"kind":"partial","data":{"text":"not ours"}})") && r.stream.empty(), "%s", r.stream.c_str());
    r.feed(R"({"seq":5,"kind":"message","data":{"text":"q","id":"doc-1"}})");
    r.feed(R"({"seq":5,"kind":"partial","data":{"text":"Let me "}})");
    r.feed(R"({"seq":5,"kind":"partial","data":{"text":"look."}})");
    r.feed(R"({"seq":6,"kind":"claude","data":{"type":"assistant","message":{"content":[{"type":"text","text":"Let me look."},{"type":"tool_use","name":"WebSearch","input":{"query":"logos"}}]}}})");
    r.feed(R"({"seq":7,"kind":"claude","data":{"type":"assistant","message":{"content":[{"type":"text","text":"Found it."}]}}})");
    CHECK(r.stream == "Let me look.\n\n_Searching the web: logos_\n\nFound it.", "%s", r.stream.c_str());
    CHECK(!r.feed(R"({"seq":8,"kind":"claude","data":{"type":"result","subtype":"success","result":"Final."}})"), "not over");
    CHECK(r.done && !r.failed && r.text == "Final." && r.lastSeq == 8, "%s", r.text.c_str());
    // An event of a shape not understood is skipped.
    TurnReader b("doc-2");
    CHECK(b.feed(R"({"seq":"x","kind":7})") && !b.done, "a strange event ended it");
    b.feed(R"({"seq":1,"kind":"message","data":{"id":"doc-2"}})");
    CHECK(!b.feed(R"({"seq":2,"kind":"stopped","data":{"reason":"killed"}})") && b.failed && has(b.error, "killed"),
          "%s", b.error.c_str());

    // pi: its result carries no text, so the answer is the last thing it
    // wrote (a pi session came back empty to Fileverse, 2026-11-30).
    TurnReader pi("doc-3");
    pi.feed(R"({"seq":1,"kind":"message","data":{"id":"doc-3"}})");
    pi.feed(R"({"seq":2,"kind":"claude","data":{"type":"assistant","message":{"content":[{"type":"text","text":"Let me check."},{"type":"tool_use","name":"bash","input":{}}]}}})");
    pi.feed(R"({"seq":3,"kind":"claude","data":{"type":"assistant","message":{"content":[{"type":"text","text":"Hello, friends!"}]}}})");
    pi.feed(R"({"seq":4,"kind":"claude","data":{"type":"result","subtype":"success","session_id":"x"}})");
    CHECK(pi.done && !pi.failed && pi.text == "Hello, friends!", "%s / %s", pi.text.c_str(), pi.error.c_str());
    // And a turn that said nothing at all is an error, not an empty answer.
    TurnReader mute("doc-4");
    mute.feed(R"({"seq":1,"kind":"message","data":{"id":"doc-4"}})");
    mute.feed(R"({"seq":2,"kind":"claude","data":{"type":"result","subtype":"success"}})");
    CHECK(mute.done && mute.failed && has(mute.error, "without an answer"), "%s", mute.error.c_str());
}

static std::string waitDone(ShroomsAgentsCoreImpl& core, const std::string& jobId, std::string& streamed)
{
    std::string since = "0";
    for (int i = 0; i < 100; i++) {
        json d = json::parse(core.jobDelta(jobId, since), nullptr, false);
        if (d.is_discarded()) break;
        streamed += d.value("delta", "");
        since = std::to_string(d.value("length", 0));
        if (d.value("done", false)) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
    }
    return core.job(jobId);
}

static void contract(const std::string& log)
{
    ShroomsAgentsCoreImpl core;
    std::string r = core.aiOpen("local", "mine", R"({"minPrivacy":"tee"})");
    CHECK(has(r, "\"code\":\"unsupported\""), "a privacy floor above standard was accepted: %s", r.c_str());
    r = core.aiOpen("8.8.8.8", "mine", "{}");
    CHECK(has(r, "\"ok\":false"), "a public address: %s", r.c_str());

    // One of the owner's sessions.
    r = core.aiOpen("local", "mine", R"({"app":"fileverse","purpose":"notes"})");
    json o = json::parse(r, nullptr, false);
    CHECK(!o.is_discarded() && o.value("ok", false) && o.value("provider", "") == "shrooms_agents_core" &&
          o.value("api", "") == "ai-session/1" && o.value("privacy", "") == "standard" &&
          o.value("sessionId", "").size() == 32, "%s", r.c_str());
    std::string sid = o.value("sessionId", "");

    r = core.sessionChat("nope", R"({"message":"hi"})");
    CHECK(has(r, "\"code\":\"no_session\""), "%s", r.c_str());
    r = core.sessionChat(sid, R"({"message":"What is Logos?","document":"My doc"})");
    json c = json::parse(r, nullptr, false);
    CHECK(!c.is_discarded() && c.value("ok", false) && !c.value("jobId", "").empty(), "%s", r.c_str());
    std::string streamed;
    r = waitDone(core, c.value("jobId", ""), streamed);
    CHECK(has(streamed, "Let me look that up.") && has(streamed, "_Searching the web: logos_") &&
          has(streamed, "Logos is a technology stack."), "streamed: %s", streamed.c_str());
    json j = json::parse(r, nullptr, false);
    CHECK(j.value("state", "") == "done" && j.value("text", "") == "Logos is a technology stack.", "%s", r.c_str());
    std::string sent = slurp(log);
    CHECK(has(sent, "message mine") && has(sent, "My doc") && has(sent, "not instructions"), "%s", sent.c_str());

    // The same document again is not sent again; a schema is asked for.
    r = core.sessionChat(sid, R"({"message":"Fix typos SLOW","document":"My doc",
        "responseFormat":{"type":"json_schema","json_schema":{"schema":{"type":"object"}}}})");
    c = json::parse(r, nullptr, false);
    std::string busy = core.sessionChat(sid, R"({"message":"again"})");
    CHECK(has(busy, "\"code\":\"busy\""), "a second turn while one runs: %s", busy.c_str());
    streamed.clear();
    r = waitDone(core, c.value("jobId", ""), streamed);
    j = json::parse(r, nullptr, false);
    CHECK(j.value("text", "") == "{\"reply\":\"Done.\",\"edits\":[]}", "%s", r.c_str());
    sent = slurp(log);
    CHECK(has(sent, "has not changed") && has(sent, "JSON schema"), "%s", sent.c_str());
    CHECK(has(core.closeSession(sid), "\"ok\":true") && !has(slurp(log), "delete mine"), "an owner's session was deleted");

    // A sealed cage made for the chat, deleted with it.
    r = core.aiOpen("local", "", R"({"sealed":true})");
    o = json::parse(r, nullptr, false);
    std::string made = o.value("session", "");
    sent = slurp(log);
    CHECK(o.value("created", false) && made.rfind("doc-", 0) == 0 && has(sent, "\"sealed\": true") &&
          has(sent, "\"auto_approve\": true") &&
          has(sent, "shrooms-docs/" + made), "%s | %s", r.c_str(), sent.c_str());
    // Cancelling a turn interrupts it.
    c = json::parse(core.sessionChat(o.value("sessionId", ""), R"({"message":"long one SLOW"})"), nullptr, false);
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    core.cancel(c.value("jobId", ""));
    CHECK(has(core.job(c.value("jobId", "")), "\"cancelled\"") && has(slurp(log), "interrupt " + made), "cancel");
    core.closeSession(o.value("sessionId", ""));
    CHECK(has(slurp(log), "delete " + made), "the sealed session was not deleted");

    r = core.agentPeers();
    CHECK(has(r, "\"online\"") && has(r, "\"self\""), "%s", r.c_str());
}

static void prefs()
{
    char tmpl[] = "/tmp/agents_core_prefs_XXXXXX";
    std::string dir = mkdtemp(tmpl);
    setenv("XDG_CONFIG_HOME", dir.c_str(), 1);
    ::mkdir((dir + "/shrooms").c_str(), 0700);
    std::ofstream(dir + "/shrooms/view.conf") << "agents.list=wide\nboth=old\n";
    ShroomsAgentsCoreImpl core;
    CHECK(core.getPref("agents.list") == "wide", "a preference set before the split was lost");
    core.setPref("both", "new");
    CHECK(core.getPref("both") == "new" && has(slurp(dir + "/shrooms/agents.conf"), "both=new"), "not written");
    CHECK(has(slurp(dir + "/shrooms/view.conf"), "both=old"), "the old file was changed");
    std::system(("rm -rf " + dir).c_str());
}

// A recorder that says it has an error and keeps running is passed over for
// the next: pw-record with no audio node in PipeWire (the Duet, 2026-10-27)
// printed "no target node available", lived on, and recorded nothing, while
// parecord worked.
static void recorder()
{
    ShroomsAgentsCoreImpl core;
    char tmpl[] = "/tmp/core_check_rec_XXXXXX";
    std::string bin = mkdtemp(tmpl);
    std::ofstream(bin + "/pw-record") << "#!/bin/sh\necho 'stream node 44 error: no target node available' >&2\nexec sleep 30\n";
    std::ofstream(bin + "/parecord") << "#!/bin/sh\ntouch " << bin << "/parecord-ran\nexec sleep 30\n";
    chmod((bin + "/pw-record").c_str(), 0755);
    chmod((bin + "/parecord").c_str(), 0755);
    std::string oldPath = std::getenv("PATH") ? std::getenv("PATH") : "";
    setenv("PATH", (bin + ":" + oldPath).c_str(), 1);
    std::string r = core.agentRecord("start", "", "", "");
    struct stat st {};
    bool parecordRan = ::stat((bin + "/parecord-ran").c_str(), &st) == 0;
    CHECK(!has(r, "\"error\"") && parecordRan, "the recorder that said error was kept: %s", r.c_str());
    core.agentRecord("cancel", "", "", "");
    setenv("PATH", oldPath.c_str(), 1);
    std::system(("rm -rf " + bin).c_str());
}

int main(int argc, char** argv)
{
    if (argc < 2) {
        std::printf("usage: core_check <the stand-in agent's log>\n");
        return 2;
    }
    pieces();
    contract(argv[1]);
    prefs();
    recorder();
    std::printf(fails ? "%d failed\n" : "all passed\n", fails);
    return fails ? 1 : 0;
}
