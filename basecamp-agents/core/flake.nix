{
  description = "Shrooms Agents Core — the network side of Shrooms Agents, and its ai-session/1 provider (ADR-084)";

  inputs = {
    logos-module-builder.url = "github:logos-co/logos-module-builder/c1572d8fab858151e2547c752a856dc96215c290";   # tag 0.4.0, as AI Gateway's
    # Optional (ADR-094): Basecamp starts it with this core when it is
    # installed, and its contract is what the builder needs to let this core
    # call it under Basecamp 0.4's access policy. Never bundled.
    # The agent, static, as a library of data the core writes out and runs
    # when no agent answers (ADR-094 step 3).
    agentbin.url = "path:../agentbin";
    ai_gateway_core = {
      url = "github:vpavlin/ai-gateway-basecamp/ea08b82be8722d0c9a4cbf7c9dba80cb70c4b661?dir=ai_gateway_core";   # 0.2.13, localEndpoint
      inputs.logos-module-builder.follows = "logos-module-builder";
    };
  };

  outputs = inputs@{ logos-module-builder, ... }:
    logos-module-builder.lib.mkLogosModule {
      src = ./.;
      configFile = ./metadata.json;
      flakeInputs = inputs;
      externalLibInputs = {
        shroomsagentblob = inputs.agentbin;
      };
    };
}
