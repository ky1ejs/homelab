# api

The schemas for the APIs this repo's services call each other over, and
the generator that turns each into both sides' code.

| Schema | Server | Clients |
|---|---|---|
| [`ci-feed.yaml`](ci-feed.yaml) | [`mac/ci-feed`](../mac/ci-feed/default.nix) on the Mac Studio | the NAS dashboard, `dashboard/`, from the pull request after the one that adds this |

The schema is the contract. Change it first, regenerate, then change the
handler and the callers:

```sh
api/generate
```

Each side's code is committed (`api.gen.go` beside its
`oapi-codegen.yaml`), and CI's `check-api` workflow fails when
regenerating would change it, so neither side can drift from the schema.
The server implements the generated `StrictServerInterface`, so a new or
changed operation the handler does not follow fails to compile.

## The generator

[oapi-codegen](https://github.com/oapi-codegen/oapi-codegen), at the
version `tools/go.mod` pins, with `oasdiff` for the breaking-change
check. Both are `tool`s of that module alone, so neither the servers nor
the dashboard take them, or their dependencies, into their own `go.mod`.

The generated code uses nothing outside Go's standard library. The
dashboard's binary holds the Docker socket and has no third-party module
by design (`dashboard/README.md`, "Why Go, and why stdlib only"), and
`mac/ci-feed` keeps the same rule. oapi-codegen's own output imports its
runtime module for two JSON helpers, so `oapi/imports.tmpl` replaces its
import list without the third-party lines, and each module's
`oapi-codegen.yaml` points `runtime` at its own `internal/oapiruntime`,
a few lines over `encoding/json`. A schema feature that needs the real
runtime then fails to compile rather than adding the module. A new
oapi-codegen version means comparing `oapi/imports.tmpl` with its own.

## Breaking changes

`check-api` runs `oasdiff breaking` on every pull request against its
base, and fails on an error. The two sides deploy apart: the Studio takes
each `hl apply`, the NAS runs whichever dashboard it last deployed, so for
a while each can be on another version of the schema. So add a field,
make the client handle its absence, and remove the old one only once both
sides are past it.

A break on purpose needs a person: they read the pull request's reason
and add the `breaking-api` label, which passes the check.
