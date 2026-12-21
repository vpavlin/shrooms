{
  description = "shrooms-agent, static, as a library the Agents core links (ADR-094 step 3)";

  # The Agents core ships the agent inside its own package, so a machine with
  # only Basecamp runs agents too: the core writes this binary out on first
  # use and starts it when no agent answers on the socket. A binary and not
  # the agent compiled into the core as a library: a cage gets its model
  # gateway by mounting the agent's own binary (`shrooms-agent llm-forward`,
  # ADR-059), so there has to be one to mount.
  #
  # The binary travels as data in a static library because that is what the
  # module builder links per architecture (an external library). A file
  # staged with a postInstall hook cannot name a per-system output.
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    # The repository root: the agent's source. Tracked files only.
    shrooms = {
      url = "path:../..";
      flake = false;
    };
  };

  outputs = { nixpkgs, shrooms, ... }:
    let
      # macOS too, for the Apple Silicon packages (#80): the agent is pure Go
      # and cross-builds; only the wrapper below differs (Mach-O).
      systems = [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" "x86_64-darwin" ];
      forAll = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in {
      packages = forAll (pkgs:
        let
          agent = (pkgs.buildGoModule.override { go = pkgs.go_1_26; }) {
            pname = "shrooms-agent";
            version = "0";
            src = shrooms;
            subPackages = [ "cmd/shrooms-agent" ];
            # Pure Go: it runs on any machine of the architecture, with
            # nothing beside it, in the cage too.
            env.CGO_ENABLED = 0;
            ldflags = [ "-s" "-w" ];
            vendorHash = "sha256-weiMZqDOaxo4LkhEGoBkUb4Jm8RSpV3n2lRgMwgHfN4=";
            doCheck = false;
          };
        in {
          inherit agent;
          # lib/libshroomsagentblob.a: the binary as the symbol
          # shrooms_agent_bin, its length as shrooms_agent_bin_len.
          # ELF on Linux; on macOS Mach-O, whose C symbols carry a leading
          # underscore and which has no .rodata or GNU-stack note.
          default = let
            darwin = pkgs.stdenv.hostPlatform.isDarwin;
            sym = n: (if darwin then "_" else "") + n;
            section = if darwin then "__TEXT,__const" else ".rodata";
            stackNote = if darwin then "" else ''.section .note.GNU-stack,"",%progbits'';
          in pkgs.runCommandCC "shroomsagentblob" { } ''
            mkdir -p $out/lib $out/include
            cat > blob.S <<EOF
              .section ${section}
              .globl ${sym "shrooms_agent_bin"}
              .p2align 4
            ${sym "shrooms_agent_bin"}:
              .incbin "${agent}/bin/shrooms-agent"
            ${sym "shrooms_agent_bin_end"}:
              .globl ${sym "shrooms_agent_bin_len"}
              .p2align 3
            ${sym "shrooms_agent_bin_len"}:
              .quad ${sym "shrooms_agent_bin_end"} - ${sym "shrooms_agent_bin"}
              ${stackNote}
            EOF
            $CC -c -fPIC blob.S -o blob.o
            $AR rcs $out/lib/libshroomsagentblob.a blob.o
            cat > $out/include/shrooms_agent_blob.h <<EOF
            #pragma once
            #include <cstdint>
            extern "C" const unsigned char shrooms_agent_bin[];
            extern "C" const std::uint64_t shrooms_agent_bin_len;
            EOF
          '';
        });
    };
}
