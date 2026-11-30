#pragma once

#include <map>
#include <memory>
#include <mutex>
#include <string>

/**
 * The document chat (ADR-084): Shrooms Agents as a provider of Basecamp's
 * ai.session, under AI Gateway's ai-session/1 contract. The view answers the
 * intent and opens a session here; the asking app's core (Fileverse's) then
 * calls the contract's methods on this module by name.
 *
 * A session is one agent session on some machine; a turn is one message to
 * it; a job follows that turn's events from the message to the harness's
 * result. What the agent writes on the way, and a short note for each tool,
 * stream through jobDelta for display; job() answers the turn's final text,
 * which the caller shows and parses in place of the stream (Fileverse's view
 * does exactly that, 2026-11-27).
 *
 * Qt-free and ASCII-only, as the module glue requires.
 */
namespace docchat {

/** A caller's turn, as ai-session/1 sends it. */
struct Turn {
    std::string message;      // the request
    std::string transcript;   // earlier messages, when the caller sends a list
    std::string context;      // the selection or cursor, for this turn only
    std::string document;     // the whole document, when the caller sent it
    bool hasDocument = false;
    std::string schema;       // the JSON schema the answer must match, or ""
};

/** Reads a turn; false with why when it is not one. */
bool parseTurn(const std::string& turnJson, Turn& turn, std::string& err);

/**
 * The text the agent gets for a turn. The document and the selection are
 * marked as content, not instructions: an agent can act, and a document is
 * whatever anybody wrote into it.
 */
std::string compose(const Turn& turn, const std::string& app, const std::string& purpose,
                    const std::string& system, bool first, bool documentChanged);

/**
 * Follows one turn through a session's events. Events before the turn's own
 * message are skipped; from it, reply text and tool notes collect in stream,
 * until the harness's result ends the turn.
 */
class TurnReader {
public:
    explicit TurnReader(std::string messageId) : id_(std::move(messageId)) {}

    /** Takes one event's JSON; false once the turn is over. */
    bool feed(const std::string& eventJson);

    long long lastSeq = 0;    // the newest numbered event seen, to resume from
    bool started = false;
    bool done = false;
    bool failed = false;
    std::string stream;       // shown while the turn runs
    std::string text;         // the final answer, once done
    std::string error;

private:
    bool feedOne(const std::string& eventJson);
    void add(const std::string& s);
    std::string id_;
    bool sawPartial_ = false; // this message's text already came as pieces
    bool needBreak_ = false;  // a tool note was last: the next text is a new paragraph
    std::string lastText_;    // the text of the newest assistant message that had any
};

/** The privacy tiers, worst to best, as AI Gateway names them. */
int privacyRank(const std::string& tier);

struct Job;
struct Session;

class Provider {
public:
    ~Provider();

    /**
     * Opens a session for an app's ai.session, after the person agreed in the
     * view. optionsJson: {app, title, purpose, system, minPrivacy, sealed}.
     * With sealed, a new session in a sealed cage is made on that machine for
     * this chat (ADR-045) and deleted when it closes; otherwise `session` is
     * one of the owner's. Answers {ok, sessionId, provider, api, model,
     * connector, privacy} or {ok:false, error, code}.
     */
    std::string open(const std::string& address, const std::string& session, const std::string& optionsJson);

    std::string chat(const std::string& sessionId, const std::string& turnJson);
    std::string job(const std::string& jobId);
    std::string jobDelta(const std::string& jobId, const std::string& since);
    std::string cancel(const std::string& jobId);
    std::string close(const std::string& sessionId);

private:
    std::shared_ptr<Job> findJob(const std::string& id);
    std::mutex mu_;
    std::map<std::string, std::shared_ptr<Session>> sessions_;
    std::map<std::string, std::shared_ptr<Job>> jobs_;
};

/** 128 random bits, as hex: a session's id is its only credential. */
std::string randomId();

}  // namespace docchat
