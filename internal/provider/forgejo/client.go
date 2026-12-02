// Package forgejo implements the Forgejo provider, built on the
// community forgejo-sdk (the same library
// github.com/emmahsax/go-git-helper uses for its own Forgejo
// integration) rather than hand-rolled HTTP, unlike internal/provider/github.
package forgejo

import (
	"context"

	sdk "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v4"
)

// pageSize is the page size requested on every paginated call — Forgejo's
// server-side default is smaller, so this bounds the number of round
// trips for a typical PR's activity.
const pageSize = 50

// Client is a minimal Forgejo REST API client, wrapping forgejo-sdk.
type Client struct {
	sdk *sdk.Client
}

// NewClient returns a Client authenticated against instanceBaseURL (e.g.
// "https://forgejo.example.com") with a personal access token.
//
// ctx is bound once here via sdk.SetContext, not passed per call — the
// SDK's methods take no context argument of their own, only a
// client-wide default set at construction. This is equivalent to
// per-call context propagation for how this package is actually used:
// Provider.Client builds a fresh Client scoped to exactly one webhook
// delivery's context, same as internal/provider/github's installation
// client.
//
// SetForgejoVersion("") skips forgejo-sdk's otherwise-automatic live
// GET /api/v1/version call at construction — this client is rebuilt on
// every webhook delivery, so skipping that extra round trip matters, and
// none of the calls this package makes are version-gated.
func NewClient(ctx context.Context, instanceBaseURL, token string) (*Client, error) {
	c, err := sdk.NewClient(instanceBaseURL, sdk.SetToken(token), sdk.SetForgejoVersion(""), sdk.SetContext(ctx))
	if err != nil {
		return nil, err
	}
	return &Client{sdk: c}, nil
}
