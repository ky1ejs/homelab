package main

// The health check: GET /healthz on the pillar container, over this stack's
// own network. The service answers 200 with no sign-in (docs/service.md in
// ky1ejs/pillar). Only the status code is read; the body is discarded unread,
// so nothing the service says can steer the agent.
//
// Healthy means three 200s in a row, two seconds apart, within the timeout.
// One 200 straight after start would pass a service that answers once and
// then falls over on its first poll.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

type healthz struct {
	url     string
	timeout time.Duration
	every   time.Duration
	need    int
	client  *http.Client
}

func newHealthz(timeout time.Duration) healthz {
	return healthz{
		url:     "http://pillar:8080/healthz",
		timeout: timeout,
		every:   2 * time.Second,
		need:    3,
		// No redirects: a 3xx is not a 200 and is not followed anywhere.
		client: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (h healthz) Healthy(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	streak := 0
	last := "no answer yet"
	for {
		code, err := h.once(ctx)
		switch {
		case err != nil && ctx.Err() != nil:
			// The timeout cut this request off; keep the answer before it,
			// which says more than "deadline exceeded".
		case err != nil:
			streak, last = 0, err.Error()
		case code != http.StatusOK:
			streak, last = 0, fmt.Sprintf("HTTP %d", code)
		default:
			streak++
			if streak >= h.need {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("/healthz did not answer 200 %d times in a row within %s; last: %s", h.need, h.timeout, last)
		case <-time.After(h.every):
		}
	}
}

func (h healthz) once(ctx context.Context) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return 0, err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	resp.Body.Close()
	return resp.StatusCode, nil
}
