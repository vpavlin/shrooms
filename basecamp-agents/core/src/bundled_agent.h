#pragma once

#include <string>

namespace agents {

/**
 * The agent this core ships (ADR-094, step 3): a machine with only Basecamp
 * runs agents with nothing else installed. Started once the core is up, and
 * whenever it is gone, unless an agent already answers on this user's socket:
 * one installed and running as a service is used as it is, never a second.
 *
 * Its binary is written out of the core on first use, under
 * ~/.local/share/shrooms-agents/bin/shrooms-agent, replaced when the core
 * ships another, and runs as a
 * child of the core: it ends with Basecamp. Its log is agent.log beside it.
 */
class BundledAgent {
public:
    /** Watches from now on, on a thread of its own, until stop(). */
    void start();
    /** Ends the agent it started, if any, and the watching. */
    void stop();
    /**
     * What it is doing, for the view: "external" (another agent answers),
     * "running", "starting", "none" (this build carries no agent) or an error.
     */
    std::string state();
};

BundledAgent& bundledAgent();

}  // namespace agents
