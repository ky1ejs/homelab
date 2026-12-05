# syntax=docker/dockerfile:1
#
# mail-relay: the homelab's one way out for email. See main.go and README.md.
#
# The build context is this directory. Build it by hand with:
#   docker build mail-relay
#
# The builder is pinned to the same digest as monitoring/Dockerfile and
# daily-brief/Dockerfile, so one `imagetools inspect` refreshes all three.
# Refresh deliberately:
#   docker buildx imagetools inspect golang:1.26-bookworm
ARG GO_IMAGE=golang:1.26-bookworm@sha256:6c5605ab3a9a9fb3c4eafe5b3d63cdbf3881caf113262b67862547b54a9db599

FROM ${GO_IMAGE} AS build
WORKDIR /src

# Standard library only, so there is no go.sum and nothing to download. CI
# fails if go.mod gains a require: this binary holds the homelab's only Gmail
# send grant.
COPY go.mod ./
COPY *.go ./

ARG VERSION=dev

# The tests cover the refusals that matter: a From that is not the account, a
# header recipient not in the envelope, a recipient not on the list, the send
# limits, and a lost Gmail answer that must not be reported either way. Run
# here so an image that skipped them cannot reach the NAS past a red CI run.
RUN go vet ./... && go test ./...

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/mail-relay .

# Scratch: the binary listens for SMTP on the internal networks and calls
# Google over HTTPS. It needs nothing from an OS but the CA bundle for the
# second. No shell, so there is nothing to exec into.
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/mail-relay /mail-relay

# Overridden by docker-compose.yml with APP_UID:APP_GID, like every other stack.
# Set here too so the image is not root if run any other way.
USER 65534:65534

ENTRYPOINT ["/mail-relay"]
CMD ["serve"]
