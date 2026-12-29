# libp2p_module for relay advertisers (ADR-090, docker/relay-advertise.Dockerfile).
#
# The module's own master with nim-libp2p moved to 03f3908, because:
#   - the catalog's 1.1.1 pins nim-libp2p e111fe4 (2026-10-06), which predates
#     the November service-discovery fixes (#3540 stream leak, #3501, #3476,
#     #3462); its advertisers got stream resets and stopped being found;
#   - module master pins 75e7097, which has none of them either;
#   - nim-libp2p master no longer builds with module master (#3561 replaced the
#     cbind TransportType); 03f3908 is the commit before it.
# This is what ran in the retest of 2026-12-03. Drop it when a libp2p_module
# release carries the fixes.
{
  inputs = {
    libp2p-module.url = "github:logos-co/logos-libp2p-module/489044ba52b01930376a6439182e6a8a5d167a6e";
    libp2p.url = "github:vacp2p/nim-libp2p/03f3908fd3c34e2c49b2e67920ffd7166e2c7e2c";
    libp2p-module.inputs.libp2p.follows = "libp2p";
  };

  outputs = { libp2p-module, ... }: {
    packages = libp2p-module.packages;
  };
}
