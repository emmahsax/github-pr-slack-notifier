// Package handler wires together webhook verification, provider API
// calls, subscription evaluation, and notifier delivery for each
// supported event type, implementing the notification rules in the
// design spec (REQ-005 through REQ-012).
package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/emmahsax/github-pr-slack-notifier/internal/config"
	"github.com/emmahsax/github-pr-slack-notifier/internal/notifier"
	"github.com/emmahsax/github-pr-slack-notifier/internal/notifier/slack"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider/forgejo"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider/github"
	"github.com/emmahsax/github-pr-slack-notifier/internal/threadstore"
)

// ErrInvalidSignature is returned by Handle when the webhook signature
// doesn't verify. Callers should map it to an HTTP 401 (not a 5xx) since
// providers retry deliveries on 5xx — a bad signature will never succeed
// on retry, unlike a transient provider/notifier API failure.
var ErrInvalidSignature = errors.New("handler: invalid webhook signature")

type Handler struct {
	provider provider.Provider
	notifier notifier.Notifier
	// username/orgAllowlist are resolved once in New(), from whichever
	// provider's config is active (REQ-001/REQ-009) — a GitHub login/org
	// list and a Forgejo one can legitimately differ, so these aren't
	// shared top-level config.
	username     string
	orgAllowlist map[string]bool
	threadStore  threadstore.Store // nil when threading isn't configured (incoming webhook delivery)
}

func New(cfg config.Config) (*Handler, error) {
	var p provider.Provider
	var username string
	var orgAllowlist map[string]bool
	switch cfg.ProviderType {
	case "github", "":
		p = github.New(cfg.GitHub)
		username = cfg.GitHub.Username
		orgAllowlist = cfg.GitHub.OrgAllowlist
	case "forgejo":
		p = forgejo.New(cfg.Forgejo)
		username = cfg.Forgejo.Username
		orgAllowlist = cfg.Forgejo.OrgAllowlist
	default:
		return nil, fmt.Errorf("handler: unknown provider type %q", cfg.ProviderType)
	}

	var n notifier.Notifier
	switch cfg.NotifierType {
	case "slack", "":
		slackNotifier, err := slack.New(cfg.Slack)
		if err != nil {
			return nil, err
		}
		n = slackNotifier
	default:
		return nil, fmt.Errorf("handler: unknown notifier type %q", cfg.NotifierType)
	}

	var store threadstore.Store
	if cfg.Slack.Method == slack.MethodBotToken {
		// Threading (REQ-015/REQ-017) is only possible with bot token
		// delivery, since only chat.postMessage returns a message ts to
		// thread future replies against.
		awsCfg, err := awsconfig.LoadDefaultConfig(context.Background())
		if err != nil {
			return nil, fmt.Errorf("load aws config: %w", err)
		}
		store = threadstore.NewDynamoDBStore(dynamodb.NewFromConfig(awsCfg), cfg.ThreadStoreTableName)
	}

	return &Handler{provider: p, notifier: n, username: username, orgAllowlist: orgAllowlist, threadStore: store}, nil
}

// WebhookMeta extracts the event-type and signature values from the raw
// request headers, in whatever header names the configured provider's
// webhook delivery uses.
func (h *Handler) WebhookMeta(headers map[string]string) (eventType, signature string) {
	return h.provider.WebhookMeta(headers)
}

// Handle verifies and routes a single webhook delivery. eventType and
// signature are whatever WebhookMeta extracted from the request headers.
func (h *Handler) Handle(ctx context.Context, eventType, signature string, body []byte) error {
	if !h.provider.VerifyWebhook(signature, body) {
		return ErrInvalidSignature
	}

	evt, err := h.provider.ParseEvent(eventType, body)
	if errors.Is(err, provider.ErrUnhandledEvent) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("parse event: %w", err)
	}
	if !h.orgAllowed(evt.RepoOwner) {
		return nil
	}

	switch evt.Kind {
	case provider.KindIssueComment:
		return h.handleIssueComment(ctx, evt)
	case provider.KindPullRequestReview:
		return h.handlePullRequestReview(ctx, evt)
	case provider.KindPullRequestReviewComment:
		return h.handlePullRequestReviewComment(ctx, evt)
	case provider.KindPullRequest:
		return h.handlePullRequest(ctx, evt)
	default:
		return nil
	}
}

func (h *Handler) orgAllowed(login string) bool {
	return h.orgAllowlist[login]
}

func (h *Handler) handleIssueComment(ctx context.Context, evt provider.Event) error {
	if evt.Action != "created" || !evt.IsPullRequestComment {
		return nil
	}
	// REQ-022 (extended): a self-authored comment still notifies, same as a
	// self-submitted review — the user wants a full Slack activity record,
	// including their own actions.

	client, err := h.provider.Client(ctx, evt.AuthRef)
	if err != nil {
		return err
	}

	// Forgejo's issue_comment delivery already embeds the full PR object
	// (unlike GitHub's, which never does) — only fetch when the event
	// didn't already carry one.
	pr := evt.PR
	if pr == nil {
		pr, err = client.PullRequest(ctx, evt.RepoOwner, evt.RepoName, evt.PRNumber)
		if err != nil {
			return err
		}
	}
	if pr.Draft { // REQ-005
		return nil
	}

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, pr, h.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, evt.RepoOwner, evt.RepoName, pr, evt.SenderLogin, "commented", preview(evt.CommentBody), evt.CommentHTMLURL)
}

// handlePullRequestReviewComment handles inline comments on a specific line
// of a PR's diff — both a thread's first comment and any replies within it,
// since GitHub delivers both via this same event with no distinguishing
// action. Unlike handleIssueComment, the event already carries the full PR
// object, so no separate fetch is needed.
func (h *Handler) handlePullRequestReviewComment(ctx context.Context, evt provider.Event) error {
	if evt.Action != "created" {
		return nil
	}
	// REQ-022 (extended): a self-authored comment still notifies — see
	// handleIssueComment.
	if evt.PR.Draft { // REQ-005
		return nil
	}

	client, err := h.provider.Client(ctx, evt.AuthRef)
	if err != nil {
		return err
	}

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, evt.PR, h.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, "commented", preview(evt.CommentBody), evt.CommentHTMLURL)
}

func (h *Handler) handlePullRequestReview(ctx context.Context, evt provider.Event) error {
	if evt.Action != "submitted" {
		return nil
	}
	if evt.PR.Draft { // REQ-005
		return nil
	}
	// Unlike comments (handleIssueComment/handlePullRequestReviewComment) and
	// commits (REQ-019), a self-submitted review is NOT excluded (REQ-022) —
	// the user wants a Slack record of their own approve/request-changes/
	// comment verdicts on a subscribed PR, same as they'd get for anyone
	// else's.
	var verb string
	switch evt.ReviewState {
	case "approved":
		verb = "approved the PR"
	case "changes_requested":
		verb = "requested changes"
	case "commented":
		verb = "commented"
	default:
		return nil // e.g. "dismissed", "pending" — not a notification trigger
	}
	detail := preview(evt.ReviewBody)

	// A "commented" review with no top-level summary text carries no
	// information of its own — GitHub creates this wrapper whenever
	// someone adds one or more inline comments (each already notified
	// separately via pull_request_review_comment, AC-018) without also
	// writing a review summary, so without this check it would show up
	// as a bare, contentless "commented" message. "approved"/
	// "changes_requested" are still notification-worthy even with no
	// text, since the verdict itself is the content.
	if evt.ReviewState == "commented" && detail == "" {
		return nil
	}

	client, err := h.provider.Client(ctx, evt.AuthRef)
	if err != nil {
		return err
	}

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, evt.PR, h.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, verb, detail, evt.ReviewHTMLURL)
}

func (h *Handler) handlePullRequest(ctx context.Context, evt provider.Event) error {
	if evt.Action == "edited" && evt.TitleChanged {
		// REQ-018: keep an existing thread header's title in sync. Not a
		// notification in its own right — no subscription check, no new
		// message — so it's handled entirely separately from the
		// action-determining switch below.
		return h.refreshThreadHeader(ctx, evt.RepoOwner, evt.RepoName, evt.PR)
	}

	// "closed" here means closed-without-merging (abandoned) — a real merge
	// is also delivered as "closed" (with Merged == true) and already has
	// its own trigger below; excluding Merged here stops a merge from also
	// firing this one (REQ-021). REQ-020/REQ-021: subscription can't be
	// computed the normal way (REQ-001) for reopen/close — the PR hasn't
	// been commented/reviewed/committed on by this event itself — so an
	// already-existing Slack thread stands in as proof of prior
	// subscription instead.
	if evt.Action == "reopened" || (evt.Action == "closed" && !evt.PR.Merged) {
		return h.notifyIfThreadExists(ctx, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, evt.Action)
	}

	var verb, url string
	switch {
	case evt.Action == "closed" && evt.PR.Merged:
		verb = "merged the PR" // REQ-011/REQ-012: notified regardless of who merged it
	case evt.Action == "labeled":
		if evt.PR.Draft { // REQ-005
			return nil
		}
		verb = fmt.Sprintf("added the %q label", evt.LabelName)
	case evt.Action == "unlabeled":
		if evt.PR.Draft { // REQ-005
			return nil
		}
		verb = fmt.Sprintf("removed the %q label", evt.LabelName)
	case evt.Action == "label_updated" || evt.Action == "label_cleared":
		// Forgejo's label-change events (unlike GitHub's "labeled"/
		// "unlabeled") carry no label name or add/remove direction at
		// all — notify generically rather than silently dropping real
		// activity. No draft check: without a label name there's no way
		// to tell whether this would itself have been draft-suppressed.
		verb = "updated the PR's labels"
	case evt.Action == "synchronize":
		if evt.PR.Draft { // REQ-005
			return nil
		}
		// REQ-022 (extended): a self-pushed commit still notifies — see
		// handleIssueComment.
		verb = "pushed a commit"
		// HeadCommitSHA is empty for providers that don't surface one on
		// this action (e.g. Forgejo's "synchronized" webhook payload) —
		// building the URL unconditionally would produce a broken
		// ".../commit/" link instead of falling back to plain text.
		if evt.HeadCommitSHA != "" {
			url = evt.RepoHTMLURL + "/commit/" + evt.HeadCommitSHA
		}
	default:
		return nil // e.g. "opened", "closed" without merge, "ready_for_review" — not triggers (REQ-007)
	}

	client, err := h.provider.Client(ctx, evt.AuthRef)
	if err != nil {
		return err
	}

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, evt.PR, h.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, verb, "", url)
}

// notify sends "@senderLogin verb[: detail]" to the notifier, grouping it
// into the PR's thread (REQ-015) when threading is available. The thread
// root is a generic header identifying the PR ("owner/repo#number
// (@author): Title"), posted once; every real notification for that PR,
// including the very first one, is a plain threaded reply under that
// header. Delivery methods that can't thread (incoming webhook) have no
// thread store at all, so every message they send is flat: the same
// header text plus the action as a blockquoted line underneath, in one
// message.
//
// verb is always present ("commented", "approved the PR", ...); detail is
// the optional freeform comment/review body preview. Only "@sender" is
// bold; the verb and detail are always plain text. url is the permalink
// to the specific comment/review, when the event carries one (comments
// and reviews always do; merges and label changes never do) — if
// present, verb is rendered as a link to it.
func (h *Handler) notify(ctx context.Context, owner, repo string, pr *provider.PullRequest, senderLogin, verb, detail, url string) error {
	header := buildHeader(owner, repo, pr)
	action := verb
	if url != "" {
		action = fmt.Sprintf("<%s|%s>", url, verb)
	}
	var actionLine string
	if detail != "" {
		actionLine = fmt.Sprintf("*@%s* %s: %s", senderLogin, action, detail)
	} else {
		actionLine = fmt.Sprintf("*@%s* %s", senderLogin, action)
	}

	if h.threadStore == nil {
		_, err := h.notifier.Send(ctx, header+"\n> "+actionLine, "")
		return err
	}

	threadTS, err := h.threadOrHeaderTS(ctx, owner, repo, pr, header)
	if err != nil {
		return err
	}

	_, err = h.notifier.Send(ctx, actionLine, threadTS)
	return err
}

// threadOrHeaderTS returns the existing thread ts for a PR, or creates the
// thread by posting header and returns its ts.
func (h *Handler) threadOrHeaderTS(ctx context.Context, owner, repo string, pr *provider.PullRequest, header string) (string, error) {
	key := threadstore.Key(owner, repo, pr.Number)

	ts, found, err := h.threadStore.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("look up thread for %s: %w", key, err)
	}
	if found {
		return ts, nil
	}

	result, err := h.notifier.Send(ctx, header, "")
	if err != nil {
		return "", fmt.Errorf("create thread header for %s: %w", key, err)
	}
	if result.ThreadTS == "" {
		return "", nil // shouldn't happen for bot_token delivery; caller's reply loses header context if it does
	}

	if err := h.threadStore.Put(ctx, key, result.ThreadTS); err != nil {
		return "", fmt.Errorf("save thread for %s: %w", key, err)
	}
	return result.ThreadTS, nil
}

// refreshThreadHeader implements REQ-018: when a PR's title changes, update
// its thread header to match, if a thread already exists for it. If no
// thread exists yet — the PR was never subscribed-and-notified, or this
// deployment uses incoming-webhook delivery, which has no headers to keep
// in sync since every flat message rebuilds its header fresh — this is a
// silent no-op, not an error.
func (h *Handler) refreshThreadHeader(ctx context.Context, owner, repo string, pr *provider.PullRequest) error {
	if h.threadStore == nil {
		return nil
	}

	key := threadstore.Key(owner, repo, pr.Number)
	ts, found, err := h.threadStore.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("look up thread for %s: %w", key, err)
	}
	if !found {
		return nil
	}

	return h.notifier.Update(ctx, ts, buildHeader(owner, repo, pr))
}

// notifyIfThreadExists implements REQ-020/REQ-021: for a "reopened" or a
// closed-without-merging pull_request event, REQ-001's normal subscription
// check doesn't apply — the event itself is neither an authorship, commit,
// review, nor comment — so an already-existing Slack thread for this PR
// stands in as proof the user was subscribed before this event. No thread
// means the user was never notified about this PR, and reopening or closing
// it alone shouldn't newly subscribe them, so this is a silent no-op rather
// than falling back to REQ-001's live API check. This only applies to
// bot-token delivery (REQ-015/REQ-016) — incoming-webhook delivery has no
// thread store to check existence against, so it's always a no-op there,
// consistent with REQ-018's treatment of the same delivery method.
func (h *Handler) notifyIfThreadExists(ctx context.Context, owner, repo string, pr *provider.PullRequest, senderLogin, action string) error {
	if h.threadStore == nil {
		return nil
	}
	if pr.Draft { // REQ-005
		return nil
	}

	key := threadstore.Key(owner, repo, pr.Number)
	_, found, err := h.threadStore.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("look up thread for %s: %w", key, err)
	}
	if !found {
		return nil
	}

	verb := "reopened the PR"
	if action == "closed" {
		verb = "closed the PR"
	}

	return h.notify(ctx, owner, repo, pr, senderLogin, verb, "", "")
}

// buildHeader formats the "owner/repo#number (@author):" portion in bold
// via Slack mrkdwn's single-asterisk syntax (wrapping the link markup
// itself still renders as a clickable bold link) — the title after it
// stays unstyled. Shared by both the thread-root header (REQ-015) and the
// first line of a flat message (REQ-017), so this one change covers both.
func buildHeader(owner, repo string, pr *provider.PullRequest) string {
	return fmt.Sprintf("*<%s|%s/%s#%d> (@%s):* %s", pr.HTMLURL, owner, repo, pr.Number, pr.Author.Login, pr.Title)
}

// previewMaxLen bounds how much of a comment/review body appears inline in
// a notification — long PR discussions shouldn't produce walls of text in
// a channel.
const previewMaxLen = 200

// preview collapses a comment/review body to a single line and truncates
// it for inline display in a notification.
func preview(body string) string {
	body = strings.Join(strings.Fields(body), " ")
	runes := []rune(body)
	if len(runes) > previewMaxLen {
		return string(runes[:previewMaxLen]) + "…"
	}
	return body
}
