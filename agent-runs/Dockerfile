# syntax=docker/dockerfile:1
#
# agent-runs: copies agent run archives from the bucket to the NAS, decrypts
# them in memory and writes the tables DuckDB reads. See README.md.
#
# PINNED by digest, the same digests as fly-mcp/Dockerfile and the other Go
# stacks: this binary holds the identity that opens every transcript. Refresh
# the stacks together, deliberately:
#   docker buildx imagetools inspect golang:1.26-bookworm
#   docker buildx imagetools inspect debian:bookworm-slim
ARG GO_IMAGE=golang:1.26-bookworm@sha256:6c5605ab3a9a9fb3c4eafe5b3d63cdbf3881caf113262b67862547b54a9db599
ARG RUNTIME_IMAGE=debian:bookworm-slim@sha256:abd67ffcfa541b485a3dff59865ab629aa048a6c613e639d36e7456b0b229241

FROM ${GO_IMAGE} AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY *.go views.sql ./

# The tests cover the archive checks, the signer against AWS's own examples,
# the copy's size and MD5 checks and what derive keeps out of the tables.
# Running them here means an image that reaches the NAS cannot have a hole
# they would catch, even if someone pushes past a red CI run.
RUN go vet ./... && go test ./...

ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/agent-runs .

FROM ${RUNTIME_IMAGE}

# Same account as every other stack. See
# obsidian-vault/DECISIONS.md#identity-1002-not-1000.
ARG APP_UID=1002
ARG APP_GID=100

ENV DEBIAN_FRONTEND=noninteractive

# ca-certificates -> the one network call is HTTPS to the bucket
# tini            -> PID 1 signal handling, so compose stop is not a SIGKILL
# No curl: `agent-runs healthcheck` is the container healthcheck.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates \
      tini \
 && rm -rf /var/lib/apt/lists/*

RUN if ! getent group "${APP_GID}" >/dev/null; then groupadd -g "${APP_GID}" app; fi \
 && useradd -u "${APP_UID}" -g "${APP_GID}" -m -d /home/app -s /bin/bash app

COPY --from=build /out/agent-runs /usr/local/bin/agent-runs

RUN agent-runs version

ENV AGENT_RUNS_DATA=/data \
    AGENT_RUNS_IDENTITY=/run/secrets/age-identity

USER app
WORKDIR /home/app

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/agent-runs"]
CMD ["loop"]
