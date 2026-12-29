#pragma once

#include <string>

#include "logos_module_context.h"

/**
 * @brief The network side of Shrooms Agents (docs/agents.md), for its view.
 *
 * Split out of shrooms_core, the mesh's core, on 2026-11-27 (ADR-084): Agents
 * and Shrooms are separate products, and an app's ai.session answer names the
 * core that serves its turns, which had to be this one and not the mesh's.
 * Agents works without a mesh (ADR-056), and now without the Shrooms module:
 * the peers to look for agents among come from the local agent.
 *
 * The view runs in Basecamp's QML sandbox, which blocks the network and
 * sockets; this runs in its own process and does both, on threads of its own
 * where a call could be slow. The view calls it synchronously:
 *
 *     logos.callModule("shrooms_agents_core", "agentsFind", [peers])
 *
 * The last six methods are the ai-session/1 contract (AI Gateway's
 * docs/ai-session-contract.md): another app's core calls them by name after
 * the person allowed an ai.session in this module's view.
 *
 * Header ASCII-only, no comment after a declaration on its line, at most four
 * arguments, string results: what the module glue reads.
 */
class ShroomsAgentsCoreImpl : public LogosModuleContext
{
public:
    /**
     * @brief Reads one of the view's preferences, or "" when never set.
     *
     * Kept in ~/.config/shrooms/agents.conf. A key not there yet is read from
     * view.conf, the file shrooms_core kept for both views before the split,
     * so nothing set before is lost.
     */
    std::string getPref(const std::string& key);

    /** @brief Writes a view preference. An empty value removes it. */
    std::string setPref(const std::string& key, const std::string& value);

    /**
     * @brief The mesh as this machine's agent sees it: {"peers":[{name, mesh,
     * overlay, online}], "self":[{name, mesh, overlay}]}, or {"error"} when
     * there is no agent here. What the view looks for agents among.
     */
    std::string agentPeers();

    /**
     * @brief AI Gateway as a model upstream of this machine's agent (ADR-094):
     * {"set":false} or {"set":true, "base", "models":[{"id"}], "since"}, from
     * the agent; never the token.
     */
    std::string aiGateway();

    /**
     * @brief Asks AI Gateway for this app's own local endpoint and hands it to
     * the agent, so caged sessions can use its models. Answers as aiGateway,
     * or {"ok":false, "code", "error"} as AI Gateway does: "needs_approval"
     * means the person approves it in AI Gateway's view, then this is called
     * again.
     */
    std::string aiGatewayConnect();

    /** @brief Makes the agent forget AI Gateway: {"set":false}, or an error. */
    std::string aiGatewayDisconnect();


    /**
     * @brief Starts looking for agents (docs/agents.md) among the given peers,
     * in the background, and returns what has been found so far.
     *
     * @param peers "name|mesh|address" entries separated by ";". Only mesh
     * addresses are probed.
     *
     * The view polls this: the network never runs on its thread.
     */
    std::string agentsFind(const std::string& peers);

    /**
     * @brief agentsFind, in two parts with a generation each. `since` is
     * "HOSTS/TASKS", the generations the view has. Answers
     * {"gen":N,"tgen":M} with "same":true or "hosts":[...] (without tasks),
     * and "tasks":{"address":{...}} only when the tasks changed.
     *
     * The view polls every few seconds and the answer, with each machine's
     * sessions and tasks, ran to hundreds of KB: carried across to the view
     * and parsed on its GUI thread each time, for nothing new (2026-10-26).
     */
    std::string agentsFindSince(const std::string& peers, const std::string& since);

    /**
     * @brief Follows one session's live stream in the background, replacing
     * whatever was followed before, from its last `tail` events ("0" for all).
     * Returns {"ok":true} or an error.
     */
    std::string agentWatch(const std::string& address, const std::string& session, const std::string& tail);

    /**
     * @brief The followed session's events after a local index, already
     * collected: {"next":N,"connected":bool,"error":"...","events":[...]}.
     */
    std::string agentEvents(const std::string& after);

    /**
     * @brief One GET to an agent's API, such as a session list or history.
     * Returns the agent's JSON, or an object with an error field.
     */
    std::string agentGet(const std::string& address, const std::string& path);

    /**
     * @brief One POST to an agent's API: a message, an answer to a prompt, a
     * setting, a new session. Returns the agent's reply, {"ok":true} when it
     * had none, or an object with an error field.
     */
    std::string agentPost(const std::string& address, const std::string& path, const std::string& body);

    /**
     * @brief Sends a local file to a session's machine, in the background.
     * Returns {"job":N}; agentJobs() reports when it is there and its path.
     */
    std::string agentUpload(const std::string& address, const std::string& session, const std::string& localPath);

    /**
     * @brief Voice notes: action "start" records from the default microphone;
     * "stop" sends the note to be transcribed on that machine, in the
     * background, and returns {"job":N}; "cancel" drops it.
     */
    std::string agentRecord(const std::string& action, const std::string& address, const std::string& session, const std::string& lang);

    /**
     * @brief Reading the model's replies aloud on this machine: action "say"
     * reads text (lang "cs" or "en"), "stop" stops, "state" returns
     * {"speaking":bool,"engine":"piper|spd-say"}.
     */
    std::string agentSpeak(const std::string& action, const std::string& text, const std::string& lang);

    /**
     * @brief The natural voice for reading aloud: action "state" reports it,
     * "setup" downloads and installs Piper with an English voice in the
     * background, "remove" deletes it.
     */
    std::string agentVoice(const std::string& action);

    /**
     * @brief Uploads and voice notes in progress or finished, and whether the
     * microphone is recording.
     */
    std::string agentJobs();

    /**
     * @brief Queues a message for a session: sent by the core in the
     * background, now if the machine answers, later if not. {"id"}.
     */
    std::string agentQueue(const std::string& address, const std::string& session, const std::string& text);

    /**
     * @brief Queues a message with files kept by agentKeep or agentPaste
     * (one path per line): each is sent to the machine just before the
     * message, which names where it was kept there. {"id":"..."}.
     */
    std::string agentQueueFiles(const std::string& address, const std::string& session, const std::string& text,
                                const std::string& files);

    /**
     * @brief Keeps a local file for the next message, needing nothing from
     * the agent's machine: {"file":"<where it is kept>"}, or an error.
     */
    std::string agentKeep(const std::string& localPath);

    /**
     * @brief The same GET (an agent path) to several machines (one address
     * per line), in the background, each on its own: {"gather":N}.
     * agentGathered() reports each machine's answer as it comes.
     */
    std::string agentGather(const std::string& addresses, const std::string& path);

    /** @brief The latest gathering: {"id","results":[{"address","done","error","body"}]}. */
    std::string agentGathered();

    /** @brief What is queued and not yet sent: [{id,address,session,kind,text,created,error,files}]. */
    std::string agentOutbox();

    /** @brief Takes something out of the queue. */
    std::string agentUnqueue(const std::string& id);

    /**
     * @brief Searches a session's whole conversation, in the background:
     * {"search":N}. agentSearched() says when it is done and what it found.
     */
    std::string agentSearch(const std::string& address, const std::string& session, const std::string& query);

    /** @brief The latest search: {"id","done","error","found":[...]}. */
    std::string agentSearched();

    /**
     * @brief Opens an http or https link in the desktop's browser: a view's
     * sandbox blocks it there. {"ok":true}, or an error.
     */
    std::string agentOpenUrl(const std::string& url);

    /**
     * @brief Keeps an image on the clipboard for the next message, as
     * agentKeep keeps a file: {"file":"..."}, or {"none":true} when the
     * clipboard holds no image and the view should paste its text as usual.
     * (The session is not needed since the image goes with the message;
     * the arguments stay for the views that pass them.)
     */
    std::string agentPaste(const std::string& address, const std::string& session);

    /**
     * @brief One DELETE to an agent's API: removing a session. Returns
     * {"ok":true} or an object with an error field.
     */
    std::string agentDelete(const std::string& address, const std::string& path);
    // A session was renamed (here or elsewhere): the copy kept of it and its
    // queued messages move to the new name.
    std::string agentMoveKept(const std::string& address, const std::string& from, const std::string& to);

    /**
     * @brief Opens a document chat for an app's ai.session, once the person
     * allowed it in the view (ADR-084). optionsJson is {app, title, purpose,
     * system, minPrivacy, sealed}; with sealed, a session in a sealed cage is
     * made on that machine for the chat. Answers the ai.session data:
     * {ok, sessionId, provider, api, model, connector, privacy}.
     */
    std::string aiOpen(const std::string& address, const std::string& session, const std::string& optionsJson);

    /** @brief ai-session/1: one turn, {ok, jobId, watchId} or {ok:false, error, code}. */
    std::string sessionChat(const std::string& sessionId, const std::string& turnJson);

    /** @brief ai-session/1: a turn's state and text, the final answer once done. */
    std::string job(const std::string& jobId);

    /** @brief ai-session/1: what streamed after `since` bytes, for display. */
    std::string jobDelta(const std::string& jobId, const std::string& since);

    /** @brief ai-session/1: interrupts the turn. */
    std::string cancel(const std::string& jobId);

    /** @brief ai-session/1: ends the chat; a sealed session made for it is deleted. */
    std::string closeSession(const std::string& sessionId);

protected:
    // Hands the agents hub its way to tell the view (agentChanged).
    void onContextReady() override;

logos_events:
    /**
     * @brief Something the Agents view shows changed: "events" (the
     * followed session's, at once for a whole event and at most every
     * 150 ms for pieces of a reply), "jobs" (an upload or voice note done)
     * or "outbox" (what waits to be sent). The view listens and reads at
     * once, and polls only slowly besides, since an event can fail to
     * arrive.
     */
    void agentChanged(const std::string& what);
};
