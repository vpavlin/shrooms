# Makes a blind relay findable through Logos Messaging's service discovery
# (ADR-090). Runs beside the relay image, never instead of it.
#
# The opposite of relay.Dockerfile in every way that matters, which is why it is
# a second image rather than a change to that one: it needs a Logos Core
# session (logosctl, Qt, a few hundred megabytes), glibc, and a libp2p node
# with a TCP port of its own. The relay stays a few megabytes on scratch, and
# an operator who doesn't want the relay found runs the relay alone.
#
# Inputs, both outside git:
#   docker/build/libp2p_module/<arch>.lgx  libp2p_module, from
#       scripts/fetch-libp2p-module.sh. Ours, not the catalog's: the catalog's
#       1.1.1 predates the November service-discovery fixes (ADR-090).
#   logosctl, fetched below from its release at a pinned checksum.

FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
ARG TARGETOS
ARG TARGETARCH
# The relay binary too, for its -probe: the advertiser checks the relay the way
# a device would before it advertises it.
RUN for c in shrooms-relay shrooms-relay-advertise; do \
      CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} GOFLAGS=-trimpath \
      go build -ldflags="-s -w -buildid=" -o /out/$c ./cmd/$c || exit 1; done

# logosctl ships only as an AppImage, which needs FUSE to run as one. It is
# unpacked here instead: the squashfs starts where the ELF runtime in front of
# it ends, which readelf can tell for any architecture, so this stage runs on
# the build machine whatever the target.
FROM --platform=$BUILDPLATFORM debian:trixie-slim AS logosctl
ARG TARGETARCH
ARG LOGOSCTL_VERSION=0.4.0
ARG LOGOSCTL_SHA256_amd64=3b466ff4053c0a5fb70d8a7c8dd4b435a6910fe6e5f6e5e9f7e3e14e224d4349
ARG LOGOSCTL_SHA256_arm64=d2d368390b951cc760347bfef5ad0ded280baec28cf164339c6c3c5cc714d254
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl squashfs-tools binutils \
    && rm -rf /var/lib/apt/lists/*
RUN set -eu; \
    case "$TARGETARCH" in amd64) a=x86_64; sum=$LOGOSCTL_SHA256_amd64 ;; arm64) a=aarch64; sum=$LOGOSCTL_SHA256_arm64 ;; \
      *) echo "no logosctl for $TARGETARCH" >&2; exit 1 ;; esac; \
    curl -fsSL -o /tmp/l.tgz "https://github.com/logos-co/logos-logoscore-cli/releases/download/$LOGOSCTL_VERSION/logosctl-$a-linux.tar.gz"; \
    echo "$sum  /tmp/l.tgz" | sha256sum -c -; \
    tar -xzf /tmp/l.tgz -C /tmp; \
    img=/tmp/logosctl-$a.AppImage; \
    off=$(readelf -h "$img" | awk '/Start of section headers/{s=$5} /Size of section headers/{z=$5} /Number of section headers/{n=$5} END{print s+z*n}'); \
    unsquashfs -q -d /opt/logosctl -o "$off" "$img"

FROM debian:trixie-slim
# Logos Core links against the system's glibc (2.39 or newer, hence trixie) and
# nothing else from it; everything else is in the AppImage. No RUN in this
# stage: for arm64 it would run under emulation, so the certificates come from
# the stage above, which runs natively.
COPY --from=logosctl /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=logosctl /opt/logosctl /opt/logosctl
COPY --from=build /out/ /usr/local/bin/
ARG TARGETARCH
COPY docker/build/libp2p_module/${TARGETARCH}.lgx /opt/libp2p_module.lgx

LABEL org.opencontainers.image.source=https://github.com/vpavlin/shrooms
LABEL org.opencontainers.image.description="Advertises a shrooms blind relay through Logos service discovery (ADR-090)"
LABEL org.opencontainers.image.licenses=MIT

# The session is rebuilt on every start: a new libp2p identity each time is
# fine, because a record is found by service, not by peer.
ENV LOGOSCTL=/opt/logosctl/AppRun \
    LOGOSCTL_CONFIG_DIR=/tmp/session \
    LIBP2P_MODULE_LGX=/opt/libp2p_module.lgx \
    SHROOMS_RELAY_BIN=/usr/local/bin/shrooms-relay \
    SHROOMS_ADVERTISE_STATUS=0.0.0.0:9103
USER 65534:65534
EXPOSE 9102/tcp 9103/tcp
ENTRYPOINT ["/usr/local/bin/shrooms-relay-advertise"]
