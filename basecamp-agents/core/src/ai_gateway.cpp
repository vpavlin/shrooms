#include "shrooms_agents_core_impl.h"
#include "shrooms_agents.h"

#include <mutex>
#include <string>

#include <nlohmann/json.hpp>
#include "logos_sdk.h"

// Apart from the rest of the core: it calls another module through the SDK
// the builder generates for this one (logos_sdk.h), which the core check,
// compiled against the SDK's headers alone, does not have. The check compiles
// a stand-in (test/core_check_stubs.cpp).

namespace {

// One call into another module at a time: the SDK's clients are not meant to
// be shared across threads.
//
// No install from here: Basecamp refuses an app's calls to package_manager
// ("access policy denies", 2026-12-16), and installing is Basecamp's to do
// with the person's click. The view asks it to with the apps.install intent.
std::mutex g_modules;

// A by-name call into another module, as JSON, under g_modules.
nlohmann::json call(LogosModules& m, const std::string& module, const std::string& method,
                    const nlohmann::json& args, int timeoutMs, std::string& err)
{
    std::lock_guard<std::mutex> lk(g_modules);
    logos::CallError cerr;
    nlohmann::json v = m.dynamic(module).invoke(method, args, &cerr, timeoutMs);
    if (!cerr.code.empty()) {
        err = cerr.code == "object_unavailable" ? module + " is not running" : cerr.code + ": " + cerr.message;
        return nullptr;
    }
    for (int i = 0; i < 2 && v.is_string(); i++) {
        nlohmann::json p = nlohmann::json::parse(v.get<std::string>(), nullptr, false);
        if (p.is_discarded()) break;
        v = p;
    }
    return v;
}

}  // namespace

std::string ShroomsAgentsCoreImpl::aiGatewayConnect()
{
    // AI Gateway gives each app a token of its own, once the person allows it
    // in AI Gateway's view; until then it answers needs_approval and the
    // view says where to approve. Requests count against this app there.
    std::string cerr;
    nlohmann::json ep = call(modules(), "ai_gateway_core", "localEndpoint",
        nlohmann::json::array({"Shrooms Agents runs coding agents on this machine, in cages, on models you route through AI Gateway."}),
        15000, cerr);
    if (!cerr.empty()) {
        std::string why = cerr.find("is not running") != std::string::npos ? "AI Gateway is not installed or not running" : cerr;
        return nlohmann::json{{"ok", false}, {"code", "unavailable"}, {"error", why}}.dump();
    }
    if (!ep.is_object()) return nlohmann::json{{"ok", false}, {"code", "bad_answer"}, {"error", "AI Gateway's answer was not one"}}.dump();
    if (!ep.value("ok", false)) {
        return nlohmann::json{{"ok", false}, {"code", ep.value("code", "")}, {"error", ep.value("error", "")}}.dump();
    }
    const std::string body = nlohmann::json{{"base", ep.value("url", "")}, {"token", ep.value("token", "")}}.dump();
    std::string out, err;
    if (!agents::request(agents::kLocal, "PUT", "/v1/llm/basecamp", body, 20, out, err)) return nlohmann::json{{"error", "agent"}, {"detail", err}}.dump();
    return out;
}
