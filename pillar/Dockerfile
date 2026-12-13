# syntax=docker/dockerfile:1
#
# pillar-deploy: the agent that keeps the NAS on the newest attested build of
# Pillar's mail service. Not the service itself: that image is built in
# ky1ejs/pillar and runs as it ships.
#
# The runtime base is the Docker CLI image, as for the dashboard's agent,
# because the agent drives `docker` and `docker compose` rather than
# reimplementing them against the Engine API. To that it adds gh, for
# `gh attestation verify`, from GitHub's release tarball checked against a
# pinned SHA-256.
#
# PINNED by digest, like every image in this repo, and it matters most for
# the containers that hold the Docker socket. Refresh deliberately:
#   docker buildx imagetools inspect golang:1.26-bookworm
#   docker buildx imagetools inspect docker:28.5-cli
# and for gh, the release's gh_<version>_checksums.txt.
ARG GO_IMAGE=golang:1.26-bookworm@sha256:6c5605ab3a9a9fb3c4eafe5b3d63cdbf3881caf113262b67862547b54a9db599
ARG RUNTIME_IMAGE=docker:28.5-cli@sha256:625d9431a9f54c5a2bc90f24f0e1c3d55b1349fd857dd85035f98c2c9acbdd4d

FROM ${GO_IMAGE} AS build
WORKDIR /src

# Standard library only: nothing to download, no go.sum.
COPY go.mod ./
COPY *.go ./

ARG VERSION=dev

# The tests are the agent's rules in executable form: verify before pull,
# never retry a refused digest, roll back to the last healthy one. Running
# them here means an image that reaches the NAS passed them.
RUN go vet ./... && go test ./...

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.Version=${VERSION}" -o /out/pillar-deploy .

# gh, fetched and checked here so the runtime image needs no curl.
ARG GH_VERSION=2.89.0
ARG GH_SHA256=d0422caade520530e76c1c558da47daebaa8e1203d6b7ff10ad7d6faba3490d8
RUN curl -fsSL -o /tmp/gh.tgz \
      "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_amd64.tar.gz" \
 && echo "${GH_SHA256}  /tmp/gh.tgz" | sha256sum -c - \
 && tar -xzf /tmp/gh.tgz -C /tmp \
 && install -m 0755 "/tmp/gh_${GH_VERSION}_linux_amd64/bin/gh" /out/gh

FROM ${RUNTIME_IMAGE}

# ca-certificates -> ghcr.io, gh's calls to GitHub's and Sigstore's trust
#                    roots, and api.github.com when deploys are recorded
# tini            -> PID 1 that passes SIGTERM on, so a stop is not a kill
#                    partway through a pull or a health check
# tzdata          -> the logs and emails in local time when TZ is set
RUN apk add --no-cache ca-certificates tini tzdata

COPY --from=build /out/pillar-deploy /usr/local/bin/pillar-deploy
COPY --from=build /out/gh /usr/local/bin/gh

# Asserted in the build, so a missing piece fails here rather than on the
# first merge to main.
RUN pillar-deploy -version \
 && gh --version \
 && docker --version \
 && docker compose version

ENTRYPOINT ["/sbin/tini", "--"]
CMD ["/usr/local/bin/pillar-deploy", "run"]
