#!/usr/bin/env bash
# Builds core_check against shrooms_agents_core's sources and runs it against a
# stand-in agent (fake_agent.py). Needs the Logos C++ SDK headers
# (LOGOS_SDK_INCLUDE) and nlohmann/json (NLOHMANN_INCLUDE), or finds both in
# the nix store.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
inc="${LOGOS_SDK_INCLUDE:-$(dirname "$(find /nix/store -maxdepth 4 -name logos_module_context.h -path '*sdk-headers*' 2>/dev/null | sort | tail -1)")}"
[ -f "$inc/logos_module_context.h" ] || { echo "no Logos SDK headers; set LOGOS_SDK_INCLUDE"; exit 2; }
nl="${NLOHMANN_INCLUDE:-$(dirname "$(dirname "$(find /nix/store -maxdepth 5 -path '*nlohmann_json*/include/nlohmann/json.hpp' 2>/dev/null | sort | tail -1)")")}"
[ -f "$nl/nlohmann/json.hpp" ] || [ -f /usr/include/nlohmann/json.hpp ] || { echo "no nlohmann/json; set NLOHMANN_INCLUDE"; exit 2; }
work="$(mktemp -d)"
trap 'kill $(jobs -p) 2>/dev/null; rm -rf "$work"' EXIT
src="$here/../core/src"
g++ -std=c++17 -O1 -Wall -pthread -I"$inc" -I"$nl" -o "$work/core_check" \
    "$here/core_check.cpp" "$src/shrooms_agents_core_impl.cpp" "$src/doc_chat.cpp" "$src/shrooms_agents.cpp" \
    "$here/core_check_stubs.cpp"
python3 -I "$here/fake_agent.py" "$work/agent.sock" "$work/agent.log" &
for _ in $(seq 50); do [ -S "$work/agent.sock" ] && break; sleep 0.1; done
touch "$work/agent.log"
SHROOMS_AGENT_SOCKET="$work/agent.sock" "$work/core_check" "$work/agent.log"
