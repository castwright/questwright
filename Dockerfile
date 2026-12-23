# syntax=docker/dockerfile:1

# questwright, the server. Build it from the repo root:
#
#   docker build -t questwright:local .
#
# Go cross-compiles, so the build stage always runs on the builder's own CPU
# and nothing needs emulating: --platform linux/amd64,linux/arm64 just works.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go run ./internal/notices > /out-notices.txt
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w" -o /out/questwright ./cmd/questwright

# Alpine rather than scratch: it carries the CA certificates the platforms need
# and a wget for health checks, for about 4 MB. No RUN down here — that's what
# would need emulation.
FROM alpine:3.25
LABEL org.opencontainers.image.source="https://github.com/castwright/questwright" \
      org.opencontainers.image.description="An idle RPG your viewers play while they watch" \
      org.opencontainers.image.licenses="AGPL-3.0"
COPY LICENSE /usr/share/licenses/questwright/LICENSE
COPY --from=build /out-notices.txt /usr/share/licenses/questwright/THIRD_PARTY_NOTICES.txt
COPY --from=build /out/questwright /usr/local/bin/questwright
# By number, so Kubernetes can check runAsNonRoot without reading /etc/passwd.
USER 65532:65532
EXPOSE 8080
# The config is mounted, never baked in. The server writes nothing to disk, so
# the root filesystem can be read-only. Extra arguments add to these.
ENTRYPOINT ["/usr/local/bin/questwright", "--config", "/etc/questwright/questwright.yaml"]
