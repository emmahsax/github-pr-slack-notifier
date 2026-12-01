// Package provider defines the provider-agnostic interface handler.go
// depends on for git-hosting platform webhook/API integration (GitHub
// today; Forgejo and others are plausible future implementations), plus
// the normalized event/PR vocabulary shared across all of them.
package provider

import (
	"context"
	"errors"
)

// ErrUnhandledEvent is returned by Provider.ParseEvent for a webhook event
// type the provider delivers but this notifier takes no action on (e.g.
// GitHub's "ping").
var ErrUnhandledEvent = errors.New("provider: event type not handled")

// Provider is a git-hosting platform's webhook/API integration — the port
// handler.go depends on instead of a concrete implementation.
type Provider interface {
	Name() string
	// WebhookMeta extracts the event-type and signature/verification
	// values from the raw request headers, in whatever header names this
	// provider's webhook delivery uses.
	WebhookMeta(headers map[string]string) (eventType, signature string)
	// VerifyWebhook reports whether signature is valid for body.
	VerifyWebhook(signature string, body []byte) bool
	// ParseEvent decodes a verified webhook body of the given event type
	// into the normalized Event.
	ParseEvent(eventType string, body []byte) (Event, error)
	// Client builds an authenticated Client scoped to authRef, an opaque
	// per-provider auth context carried on Event — callers never inspect
	// it themselves, only pass it through.
	Client(ctx context.Context, authRef string) (Client, error)
}

// Client is the minimal PR-data API surface IsSubscribed and the handler
// need from a provider, regardless of which git host it talks to.
type Client interface {
	PullRequest(ctx context.Context, owner, repo string, number int) (*PullRequest, error)
	PullRequestCommits(ctx context.Context, owner, repo string, number int) ([]Commit, error)
	PullRequestReviews(ctx context.Context, owner, repo string, number int) ([]Review, error)
	IssueComments(ctx context.Context, owner, repo string, number int) ([]Comment, error)
	ReviewComments(ctx context.Context, owner, repo string, number int) ([]Comment, error)
}
