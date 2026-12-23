package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/superfly/macaroon"
	"github.com/superfly/macaroon/flyio"
	"github.com/superfly/macaroon/resset"
)

// The Fly.io token, checked before the server starts.
//
// The token in .env is the one thing on this host that reaches Fly, so the
// server refuses to start unless that token cannot change anything there.
// `fly tokens create readonly` mints an organization token and adds an
// Organization caveat whose mask is read only. Caveats are part of the
// token's signed chain: Fly checks every one, and nobody holding the token
// can take one off. So a read-only Organization caveat in the token is proof,
// readable here without calling Fly, that every request made with it is
// limited to reads in that organization. A deploy token, an org token without
// that caveat, or a personal access token is refused with a sentence saying
// which command makes the right one.
//
// This reads the caveats only. It cannot check the signature (only Fly has
// the key), so it cannot tell a forged token from a real one. It does not need
// to: a forged token fails at Fly, and a real one is limited by what it says.

var errNotReadOnly = errors.New("FLY_API_TOKEN is not read-only")

// tokenInfo is what the server logs about the token at start: never the token.
type tokenInfo struct {
	orgID   uint64
	expires time.Time // zero when the token names no expiry
}

// tokenPartRE is one comma-separated part of a Fly macaroon token: a
// permission (fm1r, or fm2) or discharge (fm1a) token in standard base64.
var tokenPartRE = regexp.MustCompile(`^(fm1r|fm1a|fm2)_[A-Za-z0-9+/]+={0,2}$`)

// parseFlyToken returns the Authorization header value to send, and refuses a
// token that could do more than read.
func parseFlyToken(raw string, now time.Time) (string, tokenInfo, error) {
	var info tokenInfo
	tok := strings.TrimSpace(raw)
	if tok == "" {
		return "", info, errors.New("FLY_API_TOKEN is not set: make one with `fly tokens create readonly <org>`")
	}
	// `fly tokens create` prints the scheme with the token, and the docs say
	// to copy both, so both forms are accepted.
	if rest, ok := strings.CutPrefix(tok, macaroon.AuthorizationSchemeFlyV1+" "); ok {
		tok = strings.TrimSpace(rest)
	}
	if strings.HasPrefix(tok, "Bearer ") {
		return "", info, fmt.Errorf("%w: it is a personal or legacy access token, which can do anything your account can; make one with `fly tokens create readonly <org>`", errNotReadOnly)
	}
	// Each part is checked here rather than left to macaroon.Parse, which
	// skips a part it does not know (a user's fo1_ OAuth token among them).
	// Skipped here would mean sent to Fly anyway, and honoured there with all
	// of the account's rights.
	for _, part := range strings.Split(tok, ",") {
		if !tokenPartRE.MatchString(part) {
			return "", info, fmt.Errorf("%w: it is not a Fly macaroon token (FlyV1 fm2_...); make one with `fly tokens create readonly <org>`", errNotReadOnly)
		}
	}
	toks, err := macaroon.Parse(tok)
	if err != nil {
		return "", info, fmt.Errorf("%w: it could not be read as a Fly token", errNotReadOnly)
	}
	perms, _, _, _, err := macaroon.FindPermissionAndDischargeTokens(toks, flyio.LocationPermission)
	if err != nil || len(perms) != 1 {
		return "", info, fmt.Errorf("%w: it holds %d permission tokens, not one", errNotReadOnly, len(perms))
	}
	// Every part must decode: one that does not is sent to Fly unread by
	// this check, so nothing here can say what it allows.
	for _, t := range toks {
		if _, err := macaroon.Decode(t); err != nil {
			return "", info, fmt.Errorf("%w: part of it could not be read as a Fly token", errNotReadOnly)
		}
	}
	perm := perms[0]

	// Top-level caveats only. macaroon.GetCaveats also looks inside wrapper
	// caveats such as IfPresent, whose inner caveats hold only in some cases,
	// so a read-only Organization caveat there proves nothing about the rest.
	// A top-level caveat holds for every request the token makes.
	readOnly := false
	for _, c := range topLevel[*flyio.Organization](perm.UnsafeCaveats) {
		if resset.IsSubsetOf(c.Mask, resset.ActionRead) {
			readOnly = true
			info.orgID = c.ID
		}
	}
	if !readOnly {
		return "", info, fmt.Errorf("%w: it has no read-only organization caveat, so it may be able to deploy, stop or delete; make one with `fly tokens create readonly <org>`", errNotReadOnly)
	}
	for _, w := range topLevel[*macaroon.ValidityWindow](perm.UnsafeCaveats) {
		end := time.Unix(w.NotAfter, 0).UTC()
		if info.expires.IsZero() || end.Before(info.expires) {
			info.expires = end
		}
	}
	if !info.expires.IsZero() && !now.Before(info.expires) {
		return "", info, fmt.Errorf("FLY_API_TOKEN expired on %s: make a new one with `fly tokens create readonly <org>`", info.expires.Format(time.DateOnly))
	}
	return macaroon.AuthorizationSchemeFlyV1 + " " + tok, info, nil
}

// topLevel is the token's own caveats of one type, without looking inside
// wrapper caveats: those hold only in some cases.
func topLevel[T macaroon.Caveat](cs macaroon.CaveatSet) []T {
	var out []T
	for _, c := range cs.Caveats {
		if t, ok := c.(T); ok {
			out = append(out, t)
		}
	}
	return out
}
