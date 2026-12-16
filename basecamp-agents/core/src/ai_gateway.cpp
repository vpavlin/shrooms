#include "shrooms_agents_core_impl.h"
#include "shrooms_agents.h"

#include <nlohmann/json.hpp>
#include "logos_sdk.h"

// Apart from the rest of the core: it calls another module through the SDK
// the builder generates for this one (logos_sdk.h), which the core check,
// compiled against the SDK's headers alone, does not have. The check compiles
// a stand-in (test/core_check_stubs.cpp).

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
    if (!agents::request(agents::kLocal, "PUT", "/v1/llm/basecamp", body, 20, out, err)) return nlohmann::json{{"error", "agent"}, {"detail", err}}.dump();
    return out;
}
