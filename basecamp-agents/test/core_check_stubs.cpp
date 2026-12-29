// Stand-ins for what the core check cannot compile: the parts of the core
// that need the SDK the builder generates for the module (logos_sdk.h) or the
// agent it ships (shrooms_agent_blob.h). The check runs the core against a
// stand-in agent of its own, so it starts none and asks no AI Gateway.
#include "../core/src/bundled_agent.h"
#include "../core/src/shrooms_agents_core_impl.h"

namespace agents {
void BundledAgent::start() {}
void BundledAgent::stop() {}
std::string BundledAgent::state() { return "none"; }
BundledAgent& bundledAgent()
{
    static BundledAgent a;
    return a;
}
}  // namespace agents

std::string ShroomsAgentsCoreImpl::aiGatewayConnect()
{
    return "{\"ok\":false,\"code\":\"unavailable\",\"error\":\"not in the core check\"}";
}

