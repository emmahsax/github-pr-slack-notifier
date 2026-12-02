package forgejo

import (
	"context"
	"encoding/json"
	"fmt"

	sdk "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v4"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider"
	"github.com/emmahsax/github-pr-slack-notifier/internal/webhook"
)

func toProviderPullRequest(pr *sdk.PullRequest) *provider.PullRequest {
	if pr == nil {
		return nil
	}
	return &provider.PullRequest{
		Number:  int(pr.Index),
		Draft:   pr.Draft,
		Merged:  pr.HasMerged,
		Author:  toUser(pr.Poster),
		HTMLURL: pr.HTMLURL,
		Title:   pr.Title,
	}
}

// ParseEvent decodes a Forgejo webhook body of the given event type into
// the provider-agnostic Event. Returns provider.ErrUnhandledEvent for
// event types this notifier doesn't act on.
func ParseEvent(eventType string, body []byte) (provider.Event, error) {
	switch eventType {
	case "issue_comment":
		return parseIssueComment(body)
	case "pull_request_approved":
		return parsePullRequestReview(body, "approved")
	case "pull_request_rejected":
		return parsePullRequestReview(body, "changes_requested")
	case "pull_request_comment":
		return parsePullRequestReview(body, "commented")
	case "pull_request":
		return parsePullRequest(body)
	default:
		return provider.Event{}, provider.ErrUnhandledEvent
	}
}

func parseIssueComment(body []byte) (provider.Event, error) {
	var evt IssueCommentPayload
	if err := json.Unmarshal(body, &evt); err != nil {
		return provider.Event{}, fmt.Errorf("decode issue_comment: %w", err)
	}

	var pr *provider.PullRequest
	if evt.IsPull {
		pr = toProviderPullRequest(evt.PullRequest)
	}

	return provider.Event{
		Kind:                 provider.KindIssueComment,
		RepoOwner:            evt.Repository.Owner.UserName,
		RepoName:             evt.Repository.Name,
		RepoHTMLURL:          evt.Repository.HTMLURL,
		SenderLogin:          evt.Sender.UserName,
		Action:               evt.Action,
		PR:                   pr,
		PRNumber:             int(evt.Issue.Index),
		IsPullRequestComment: evt.IsPull,
		CommentBody:          evt.Comment.Body,
		CommentHTMLURL:       evt.Comment.HTMLURL,
	}, nil
}

// parsePullRequestReview handles Forgejo's three review-verdict wire
// events (pull_request_approved/pull_request_rejected/pull_request_comment)
// — each delivered as a PullRequestPayload with Action always "reviewed",
// the verdict distinguished only by which event-type header fired. state
// is the already-resolved canonical ReviewState ("approved"/
// "changes_requested"/"commented") handler.go expects.
func parsePullRequestReview(body []byte, state string) (provider.Event, error) {
	var evt PullRequestPayload
	if err := json.Unmarshal(body, &evt); err != nil {
		return provider.Event{}, fmt.Errorf("decode pull request review event: %w", err)
	}

	var reviewBody string
	if evt.Review != nil {
		reviewBody = evt.Review.Content
	}

	return provider.Event{
		Kind:        provider.KindPullRequestReview,
		RepoOwner:   evt.Repository.Owner.UserName,
		RepoName:    evt.Repository.Name,
		RepoHTMLURL: evt.Repository.HTMLURL,
		SenderLogin: evt.Sender.UserName,
		// handler.handlePullRequestReview requires Action == "submitted" to
		// proceed — Forgejo's event *type* is itself the verdict/trigger,
		// so there's no separate action string to translate; "submitted"
		// is supplied here to satisfy that check.
		Action:        "submitted",
		PR:            toProviderPullRequest(evt.PullRequest),
		PRNumber:      int(evt.Index),
		ReviewState:   state,
		ReviewBody:    reviewBody,
		ReviewHTMLURL: "", // not provided by Forgejo's webhook payload
	}, nil
}

func parsePullRequest(body []byte) (provider.Event, error) {
	var evt PullRequestPayload
	if err := json.Unmarshal(body, &evt); err != nil {
		return provider.Event{}, fmt.Errorf("decode pull_request: %w", err)
	}

	action := evt.Action
	titleChanged := false
	switch evt.Action {
	case "synchronized":
		// Translate Forgejo's spelling onto GitHub's canonical "synchronize"
		// so handler.go needs no provider-specific branching. Note: Forgejo's
		// webhook payload carries no new-head-commit-SHA field at all for
		// this action (confirmed against the server's own sending code), so
		// Event.HeadCommitSHA is left empty here — the "pushed a commit"
		// notification will render without a commit permalink.
		action = "synchronize"
	case "edited":
		titleChanged = evt.Changes != nil && evt.Changes.Title != nil
	}

	return provider.Event{
		Kind:        provider.KindPullRequest,
		RepoOwner:   evt.Repository.Owner.UserName,
		RepoName:    evt.Repository.Name,
		RepoHTMLURL: evt.Repository.HTMLURL,
		SenderLogin: evt.Sender.UserName,
		Action:      action,
		PR:          toProviderPullRequest(evt.PullRequest),
		PRNumber:    int(evt.Index),
		// LabelName/HeadCommitSHA deliberately left empty: Forgejo's
		// label_updated/label_cleared and synchronized deliveries carry
		// neither (confirmed against the server's own sending code) —
		// handler.go's "label_updated"/"label_cleared" case notifies with
		// generic text rather than a specific label name.
		TitleChanged: titleChanged,
	}, nil
}

// WebhookMeta extracts the event-type and signature header values Forgejo
// uses for webhook deliveries (headers arrive lower-cased).
func WebhookMeta(headers map[string]string) (eventType, signature string) {
	return headers["x-forgejo-event"], headers["x-forgejo-signature"]
}

// Provider is the real Forgejo Provider implementation, authenticating
// via a personal access token (no JWT/installation-token exchange, unlike
// GitHub).
type Provider struct {
	cfg Config
}

func New(cfg Config) *Provider { return &Provider{cfg: cfg} }

func (p *Provider) Name() string { return "forgejo" }

func (p *Provider) WebhookMeta(headers map[string]string) (string, string) {
	return WebhookMeta(headers)
}

func (p *Provider) VerifyWebhook(signature string, body []byte) bool {
	return webhook.VerifySignatureHex(p.cfg.WebhookSecret, signature, body)
}

func (p *Provider) ParseEvent(eventType string, body []byte) (provider.Event, error) {
	return ParseEvent(eventType, body)
}

// Client returns a token-authenticated Client. authRef is ignored — unlike
// GitHub's per-installation token exchange, a Forgejo personal access
// token is valid as-is, with no opaque per-event auth context needed.
func (p *Provider) Client(ctx context.Context, authRef string) (provider.Client, error) {
	return NewClient(ctx, p.cfg.BaseURL, p.cfg.Token)
}

var _ provider.Provider = (*Provider)(nil)
