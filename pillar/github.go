package main

// Deploys recorded on GitHub, as deployments of ky1ejs/pillar in the
// environment githubEnvironment, so the repo's Deployments page shows which
// commit runs on the NAS and how each deploy went. Off unless
// PILLAR_DEPLOY_GITHUB_DEPLOYMENTS_TOKEN is set (README.md#deploys-on-github).
//
// Best effort, always: a call that fails is logged and changes nothing about
// the deploy. The repo is public, so what is sent is only what anyone can
// already see: a commit of main, the image digest (public on ghcr.io), the
// word NAS, and a fixed sentence. No address, host name or log line.
//
// Two calls, both to api.github.com and both writes: create a deployment,
// then give it a status. The one thing read back is the new deployment's id,
// which must be a positive whole number, kept in the state folder so that a
// later failure can mark that deployment inactive.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The environment the deployments go in. Not "production": GitHub marks the
// older deployments of a non-production environment inactive when a new one
// succeeds, which is what keeps one deployment showing as live.
const githubEnvironment = "nas"

// The three of GitHub's deployment states the agent sets.
const (
	deploySuccess  = "success"  // running and healthy
	deployFailure  = "failure"  // started, and failed its health check
	deployInactive = "inactive" // was live, and is not any more
)

type deployments interface {
	// Record creates a deployment of commit, gives it a status, and
	// returns the deployment's id.
	Record(ctx context.Context, commit, digest, state, description string) (int64, error)
	// Deactivate marks deployment id inactive.
	Deactivate(ctx context.Context, id int64, description string) error
}

type githubDeployments struct {
	base   string // https://api.github.com; a test server in the tests
	token  string
	client *http.Client
}

func newGitHubDeployments(token string) githubDeployments {
	return githubDeployments{
		base:  "https://api.github.com",
		token: token,
		client: &http.Client{
			Timeout: 20 * time.Second,
			// A redirect would carry the token somewhere the agent did not
			// choose; GitHub answers these calls without one.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (g githubDeployments) Record(ctx context.Context, commit, digest, state, description string) (int64, error) {
	if !commitRe.MatchString(commit) {
		return 0, fmt.Errorf("%q is not a commit", commit)
	}
	var made struct {
		ID int64 `json:"id"`
	}
	err := g.post(ctx, "/repos/"+sourceRepo+"/deployments", map[string]any{
		"ref":         commit,
		"environment": githubEnvironment,
		"description": shorten(description),
		// Without these GitHub would merge main into the ref, and refuse the
		// deployment unless every check on the commit passed. Neither is
		// wanted for a record of what already happened.
		"auto_merge":        false,
		"required_contexts": []string{},
		"payload":           map[string]string{"digest": digest},
	}, &made)
	if err != nil {
		return 0, fmt.Errorf("create the deployment: %w", err)
	}
	if made.ID <= 0 {
		return 0, errors.New("create the deployment: GitHub's answer has no id")
	}
	if err := g.status(ctx, made.ID, state, description); err != nil {
		return made.ID, err
	}
	return made.ID, nil
}

func (g githubDeployments) Deactivate(ctx context.Context, id int64, description string) error {
	return g.status(ctx, id, deployInactive, description)
}

func (g githubDeployments) status(ctx context.Context, id int64, state, description string) error {
	err := g.post(ctx, fmt.Sprintf("/repos/%s/deployments/%d/statuses", sourceRepo, id), map[string]any{
		"state":       state,
		"description": shorten(description),
		// The older deployments in the environment go inactive when this one
		// succeeds.
		"auto_inactive": true,
	}, nil)
	if err != nil {
		return fmt.Errorf("set deployment %d to %s: %w", id, state, err)
	}
	return nil
}

// post sends body as JSON and wants 201 back. into, when not nil, gets the
// answer's JSON; the rest of the answer is read no further than 64 KiB.
func (g githubDeployments) post(ctx context.Context, path string, body, into any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "pillar-deploy")
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		// GitHub's message says why (a token without the permission, an
		// expired one), and is about this request, not the user.
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(answer, &e)
		msg := strings.Join(strings.Fields(e.Message), " ")
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, clip(msg, 200))
	}
	if into != nil {
		if err := json.Unmarshal(answer, into); err != nil {
			return fmt.Errorf("read GitHub's answer: %w", err)
		}
	}
	return nil
}

// shorten keeps a description within the 140 characters GitHub allows.
func shorten(s string) string {
	if r := []rune(s); len(r) > 140 {
		return string(r[:137]) + "..."
	}
	return s
}
