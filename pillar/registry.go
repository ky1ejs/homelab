package main

// Reading :main's digest from ghcr.io, anonymously.
//
// pillar-service is a public package, so a pull token costs no credential:
// ghcr hands one to anyone who asks for the pull scope. The digest comes from
// the manifest's Docker-Content-Digest header on a HEAD, which is the digest
// of the image index that image.yml attests, not of one platform's manifest.
//
// This is the agent's only input from the network that decides anything, and
// what it can decide is limited: a digest that fails the regexp is an error,
// and any digest it returns still has to pass `gh attestation verify` before
// it is pulled. A registry that lied could at worst name an image that fails
// verification, which is refused and emailed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ghcr struct {
	base   string // https://ghcr.io, or a test server
	repo   string // ky1ejs/pillar-service
	tag    string
	client *http.Client
}

func newGHCR() ghcr {
	return ghcr{
		base:   "https://ghcr.io",
		repo:   strings.TrimPrefix(serviceImage, "ghcr.io/"),
		tag:    serviceTag,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// The manifest types a multi-platform push can produce. Asking for the index
// types is what makes the registry answer with the index's digest rather
// than pick one platform for us.
var manifestAccept = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

func (g ghcr) Digest(ctx context.Context) (string, error) {
	tok, err := g.token(ctx)
	if err != nil {
		return "", err
	}
	u := fmt.Sprintf("%s/v2/%s/manifests/%s", g.base, g.repo, url.PathEscape(g.tag))
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", manifestAccept)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := g.client.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("manifest: HTTP %d", resp.StatusCode)
	}
	d := strings.TrimSpace(resp.Header.Get("Docker-Content-Digest"))
	if !validDigest(d) {
		return "", fmt.Errorf("manifest: no usable digest in the answer (got %q)", clip(d, 80))
	}
	return d, nil
}

func (g ghcr) token(ctx context.Context) (string, error) {
	u := fmt.Sprintf("%s/token?scope=%s&service=ghcr.io", g.base,
		url.QueryEscape("repository:"+g.repo+":pull"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// 401 or 403 here is what a private package looks like.
		return "", fmt.Errorf("pull token: HTTP %d (is %s still public?)", resp.StatusCode, serviceImage)
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return "", fmt.Errorf("pull token: %w", err)
	}
	if body.Token == "" {
		return "", errors.New("pull token: empty")
	}
	return body.Token, nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
