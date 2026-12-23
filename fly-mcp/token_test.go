package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/superfly/macaroon"
	"github.com/superfly/macaroon/flyio"
	"github.com/superfly/macaroon/resset"
)

var tokenNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// mintFly makes a Fly-shaped token with the given caveats, signed by a key
// only this test knows: the parser reads caveats and never checks the
// signature, which only Fly can.
func mintFly(t *testing.T, loc string, cavs ...macaroon.Caveat) string {
	t.Helper()
	m, err := macaroon.New([]byte("kid"), loc, macaroon.NewSigningKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Add(cavs...); err != nil {
		t.Fatal(err)
	}
	s, err := m.String()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readOnlyOrg(id uint64) *flyio.Organization {
	return &flyio.Organization{ID: id, Mask: resset.ActionRead}
}

func window(notAfter time.Time) *macaroon.ValidityWindow {
	return &macaroon.ValidityWindow{NotBefore: tokenNow.Add(-time.Hour).Unix(), NotAfter: notAfter.Unix()}
}

func TestParseFlyTokenAcceptsReadOnly(t *testing.T) {
	tok := mintFly(t, flyio.LocationPermission, readOnlyOrg(42), window(tokenNow.Add(365*24*time.Hour)))
	for _, raw := range []string{tok, "FlyV1 " + tok, "  FlyV1 " + tok + "\n"} {
		header, info, err := parseFlyToken(raw, tokenNow)
		if err != nil {
			t.Fatalf("%q: %v", raw[:10], err)
		}
		if header != "FlyV1 "+tok {
			t.Errorf("header = %q, want the scheme and the token once", header[:20])
		}
		if info.orgID != 42 {
			t.Errorf("orgID = %d", info.orgID)
		}
		if want := tokenNow.Add(365 * 24 * time.Hour).Truncate(time.Second); !info.expires.Equal(want) {
			t.Errorf("expires = %v, want %v", info.expires, want)
		}
	}
}

func TestParseFlyTokenReadOnlyWithNarrowerCaveats(t *testing.T) {
	// An app-attenuated readonly token: the org caveat stays, an Apps caveat
	// narrows it further. Still read-only.
	apps := &flyio.Apps{Apps: resset.ResourceSet[uint64, resset.Action]{7: resset.ActionRead}}
	tok := mintFly(t, flyio.LocationPermission, readOnlyOrg(42), apps)
	if _, info, err := parseFlyToken(tok, tokenNow); err != nil || !info.expires.IsZero() {
		t.Fatalf("err = %v, expires = %v", err, info.expires)
	}
	// The earliest of several windows is the one that holds.
	early := tokenNow.Add(24 * time.Hour)
	tok = mintFly(t, flyio.LocationPermission, readOnlyOrg(42), window(tokenNow.Add(48*time.Hour)), window(early))
	if _, info, err := parseFlyToken(tok, tokenNow); err != nil || !info.expires.Equal(early.Truncate(time.Second)) {
		t.Fatalf("err = %v, expires = %v, want %v", err, info.expires, early)
	}
}

func TestParseFlyTokenRefuses(t *testing.T) {
	ro := mintFly(t, flyio.LocationPermission, readOnlyOrg(42))
	cases := map[string]string{
		"blank":                 "  ",
		"personal token":        "Bearer abcdef0123456789",
		"oauth part":            ro + ",fo1_c2VjcmV0",
		"bare oauth":            "fo1_c2VjcmV0",
		"not a token":           "hello",
		"bad base64":            "fm2_!!!",
		"empty part":            ro + ",",
		"org, all actions":      mintFly(t, flyio.LocationPermission, &flyio.Organization{ID: 42, Mask: resset.ActionAll}),
		"org, read and write":   mintFly(t, flyio.LocationPermission, &flyio.Organization{ID: 42, Mask: resset.ActionRead | resset.ActionWrite}),
		"apps only, no org":     mintFly(t, flyio.LocationPermission, &flyio.Apps{Apps: resset.ResourceSet[uint64, resset.Action]{7: resset.ActionRead}}),
		"no caveats":            mintFly(t, flyio.LocationPermission),
		"two permission tokens": ro + "," + mintFly(t, flyio.LocationPermission, &flyio.Organization{ID: 42, Mask: resset.ActionAll}),
		"no permission token":   mintFly(t, "https://example.com/elsewhere", readOnlyOrg(42)),
		"expired":               mintFly(t, flyio.LocationPermission, readOnlyOrg(42), window(tokenNow.Add(-time.Minute))),
		"undecodable part":      ro + ",fm2_AAAA",
		// The only read-only Organization caveat sits inside IfPresent, which
		// holds it only when its condition applies; Else allows everything.
		"read-only only inside IfPresent": mintFly(t, flyio.LocationPermission, &resset.IfPresent{
			Ifs:  macaroon.NewCaveatSet(readOnlyOrg(42)),
			Else: resset.ActionAll,
		}),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			header, _, err := parseFlyToken(raw, tokenNow)
			if err == nil {
				t.Fatalf("accepted")
			}
			if header != "" {
				t.Errorf("returned a header with the error")
			}
			// The error is logged: it must never hold the token.
			if s := strings.TrimSpace(raw); len(s) > 8 && strings.Contains(err.Error(), s) {
				t.Errorf("error quotes the token: %v", err)
			}
			if strings.Contains(err.Error(), "c2VjcmV0") {
				t.Errorf("error quotes part of the token: %v", err)
			}
		})
	}
}

func TestParseFlyTokenRefusalsAreTyped(t *testing.T) {
	tok := mintFly(t, flyio.LocationPermission, &flyio.Organization{ID: 1, Mask: resset.ActionAll})
	if _, _, err := parseFlyToken(tok, tokenNow); !errors.Is(err, errNotReadOnly) {
		t.Fatalf("err = %v, want errNotReadOnly", err)
	}
}
