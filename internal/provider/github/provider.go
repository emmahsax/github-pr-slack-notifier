package github

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/emmahsax/github-pr-slack-notifier/internal/provider"
	"github.com/emmahsax/github-pr-slack-notifier/internal/webhook"
)

// ParseEvent decodes a GitHub webhook body of the given event type into
// the provider-agnostic Event. Returns provider.ErrUnhandledEvent for
// event types this notifier doesn't act on (e.g. "ping").
func ParseEvent(eventType string, body []byte) (provider.Event, error) {
	switch eventType {
	case "issue_comment":
		return parseIssueComment(body)
	case "pull_request_review":
		return parsePullRequestReview(body)
	case "pull_request_review_comment":
		return parsePullRequestReviewComment(body)
	case "pull_request":
		return parsePullRequest(body)
	default:
		return provider.Event{}, provider.ErrUnhandledEvent
	}
}

func parseIssueComment(body []byte) (provider.Event, error) {
	var evt IssueCommentEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		return provider.Event{}, fmt.Errorf("decode issue_comment: %w", err)
	}
	return provider.Event{
		Kind:                 provider.KindIssueComment,
		RepoOwner:            evt.Repository.Owner.Login,
		RepoName:             evt.Repository.Name,
		RepoHTMLURL:          evt.Repository.HTMLURL,
		AuthRef:              strconv.FormatInt(evt.Installation.ID, 10),
		SenderLogin:          evt.Sender.Login,
		Action:               evt.Action,
		PRNumber:             evt.Issue.Number,
		IsPullRequestComment: evt.Issue.PullRequest != nil,
		CommentBody:          evt.Comment.Body,
		CommentHTMLURL:       evt.Comment.HTMLURL,
	}, nil
}

func parsePullRequestReview(body []byte) (provider.Event, error) {
	var evt PullRequestReviewEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		return provider.Event{}, fmt.Errorf("decode pull_request_review: %w", err)
	}
	pr := evt.PullRequest
	return provider.Event{
		Kind:          provider.KindPullRequestReview,
		RepoOwner:     evt.Repository.Owner.Login,
		RepoName:      evt.Repository.Name,
		RepoHTMLURL:   evt.Repository.HTMLURL,
		AuthRef:       strconv.FormatInt(evt.Installation.ID, 10),
		SenderLogin:   evt.Sender.Login,
		Action:        evt.Action,
		PR:            &pr,
		PRNumber:      pr.Number,
		ReviewState:   evt.Review.State,
		ReviewBody:    evt.Review.Body,
		ReviewHTMLURL: evt.Review.HTMLURL,
	}, nil
}

func parsePullRequestReviewComment(body []byte) (provider.Event, error) {
	var evt PullRequestReviewCommentEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		return provider.Event{}, fmt.Errorf("decode pull_request_review_comment: %w", err)
	}
	pr := evt.PullRequest
	return provider.Event{
		Kind:                 provider.KindPullRequestReviewComment,
		RepoOwner:            evt.Repository.Owner.Login,
		RepoName:             evt.Repository.Name,
		RepoHTMLURL:          evt.Repository.HTMLURL,
		AuthRef:              strconv.FormatInt(evt.Installation.ID, 10),
		SenderLogin:          evt.Sender.Login,
		Action:               evt.Action,
		PR:                   &pr,
		PRNumber:             pr.Number,
		IsPullRequestComment: true,
		CommentBody:          evt.Comment.Body,
		CommentHTMLURL:       evt.Comment.HTMLURL,
	}, nil
}

func parsePullRequest(body []byte) (provider.Event, error) {
	var evt PullRequestEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		return provider.Event{}, fmt.Errorf("decode pull_request: %w", err)
	}
	pr := evt.PullRequest
	return provider.Event{
		Kind:          provider.KindPullRequest,
		RepoOwner:     evt.Repository.Owner.Login,
		RepoName:      evt.Repository.Name,
		RepoHTMLURL:   evt.Repository.HTMLURL,
		AuthRef:       strconv.FormatInt(evt.Installation.ID, 10),
		SenderLogin:   evt.Sender.Login,
		Action:        evt.Action,
		PR:            &pr,
		PRNumber:      pr.Number,
		LabelName:     evt.Label.Name,
		TitleChanged:  evt.Changes.Title != nil,
		HeadCommitSHA: evt.After,
	}, nil
}

// WebhookMeta extracts the event-type and signature header values GitHub
// uses for Lambda Function URL deliveries (headers arrive lower-cased).
func WebhookMeta(headers map[string]string) (eventType, signature string) {
	return headers["x-github-event"], headers["x-hub-signature-256"]
}

// Provider is the real GitHub Provider implementation, authenticating via
// a GitHub App (JWT + per-installation access token exchange).
type Provider struct {
	cfg Config
}

func New(cfg Config) *Provider { return &Provider{cfg: cfg} }

func (p *Provider) Name() string { return "github" }

func (p *Provider) WebhookMeta(headers map[string]string) (string, string) {
	return WebhookMeta(headers)
}

func (p *Provider) VerifyWebhook(signature string, body []byte) bool {
	return webhook.VerifySignature(p.cfg.WebhookSecret, signature, body)
}

func (p *Provider) ParseEvent(eventType string, body []byte) (provider.Event, error) {
	return ParseEvent(eventType, body)
}

// Client exchanges the GitHub App's JWT for an installation access token
// scoped to authRef (the installation ID, as a decimal string) and
// returns a Client authenticated with it.
func (p *Provider) Client(ctx context.Context, authRef string) (provider.Client, error) {
	installationID, err := strconv.ParseInt(authRef, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("github: invalid installation id %q: %w", authRef, err)
	}

	var opts []ClientOption
	if p.cfg.BaseURL != "" {
		opts = append(opts, WithBaseURL(p.cfg.BaseURL))
	}

	appJWT, err := AppJWT(p.cfg.AppID, p.cfg.AppPrivateKey, time.Now())
	if err != nil {
		return nil, fmt.Errorf("build app jwt: %w", err)
	}
	token, err := NewAppClient(appJWT, opts...).InstallationToken(ctx, installationID)
	if err != nil {
		return nil, fmt.Errorf("exchange installation token: %w", err)
	}
	return NewInstallationClient(token, opts...), nil
}

var _ provider.Provider = (*Provider)(nil)
