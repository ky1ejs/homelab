# syntax=docker/dockerfile:1
#
# fly-logs-mcp: the recent logs of a few Fly.io apps as a remote MCP server,
# read-only. See README.md.
#
# PINNED by digest, and the same digests as gmail-mcp/Dockerfile and
# vault-mcp/Dockerfile: this binary holds a token that reads every app in a
# Fly organization, and it is reachable from the internet. Refresh the stacks
# together, deliberately:
#   docker buildx imagetools inspect golang:1.26-bookworm
#   docker buildx imagetools inspect debian:bookworm-slim
ARG GO_IMAGE=golang:1.26-bookworm@sha256:6c5605ab3a9a9fb3c4eafe5b3d63cdbf3881caf113262b67862547b54a9db599
ARG RUNTIME_IMAGE=debian:bookworm-slim@sha256:abd67ffcfa541b485a3dff59865ab629aa048a6c613e639d36e7456b0b229241

FROM ${GO_IMAGE} AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY *.go ./

# The tests are the read-only token check, the app allowlist, the audience
# and subject checks and the output bounds. Running them here means an image
# that reaches the NAS cannot have a hole those tests would catch, even if
# someone pushes past a red CI run.
RUN go vet ./... && go test ./...

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/fly-logs-mcp .

FROM ${RUNTIME_IMAGE}

# Same account as every other stack. See
# obsidian-vault/DECISIONS.md#identity-1002-not-1000.
ARG APP_UID=1002
ARG APP_GID=100

ENV DEBIAN_FRONTEND=noninteractive

# ca-certificates -> every call this server makes is HTTPS to Fly or WorkOS
# tini            -> PID 1 signal handling, so compose stop is not a SIGKILL
# No curl: `fly-logs-mcp -healthcheck` is the container healthcheck.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates \
      tini \
 && rm -rf /var/lib/apt/lists/*

RUN if ! getent group "${APP_GID}" >/dev/null; then groupadd -g "${APP_GID}" app; fi \
 && useradd -u "${APP_UID}" -g "${APP_GID}" -m -d /home/app -s /bin/bash app

COPY --from=build /out/fly-logs-mcp /usr/local/bin/fly-logs-mcp

RUN fly-logs-mcp -version

ENV MCP_ADDR=:8080

# Nothing is kept on disk: the token comes from the environment and every
# answer is read from Fly when asked.
USER app
WORKDIR /home/app

EXPOSE 8080

ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["/usr/local/bin/fly-logs-mcp"]
