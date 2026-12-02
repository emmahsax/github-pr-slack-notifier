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

	"github.com/emmahsax/pr-notifier/internal/config"
	"github.com/emmahsax/pr-notifier/internal/notifier"
	"github.com/emmahsax/pr-notifier/internal/notifier/slack"
	"github.com/emmahsax/pr-notifier/internal/provider"
	"github.com/emmahsax/pr-notifier/internal/provider/forgejo"
	"github.com/emmahsax/pr-notifier/internal/provider/github"
	"github.com/emmahsax/pr-notifier/internal/threadstore"
)

// ErrInvalidSignature is returned by Handle when the webhook signature
// doesn't verify against any configured provider instance. Callers should
// map it to an HTTP 401 (not a 5xx) since providers retry deliveries on
// 5xx — a bad signature will never succeed on retry, unlike a transient
// provider/notifier API failure.
var ErrInvalidSignature = errors.New("handler: invalid webhook signature")

// providerInstance is one configured, live git-hosting platform to watch.
type providerInstance struct {
	name         string
	provider     provider.Provider
	username     string
	orgAllowlist map[string]bool
}

// notifierInstance is one configured, live chat destination to deliver to.
type notifierInstance struct {
	name              string
	notifier          notifier.Notifier
	supportsThreading bool // true only for a Slack instance using bot_token
}

type Handler struct {
	providers   []providerInstance
	notifiers   []notifierInstance
	threadStore threadstore.Store // nil unless at least one notifier instance supports threading
}

func New(cfg config.Config) (*Handler, error) {
	providers := make([]providerInstance, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		var prov provider.Provider
		var username string
		var orgAllowlist map[string]bool
		switch p.Type {
		case "github":
			prov = github.New(p.GitHub)
			username = p.GitHub.Username
			orgAllowlist = p.GitHub.OrgAllowlist
		case "forgejo":
			prov = forgejo.New(p.Forgejo)
			username = p.Forgejo.Username
			orgAllowlist = p.Forgejo.OrgAllowlist
		default:
			return nil, fmt.Errorf("handler: unknown provider type %q", p.Type)
		}
		providers = append(providers, providerInstance{
			name:         p.Name,
			provider:     prov,
			username:     username,
			orgAllowlist: orgAllowlist,
		})
	}
	if len(providers) == 0 {
		return nil, errors.New("handler: no providers configured")
	}

	notifiers := make([]notifierInstance, 0, len(cfg.Notifiers))
	needsThreadStore := false
	for _, n := range cfg.Notifiers {
		switch n.Type {
		case "slack":
			sn, err := slack.New(n.Slack)
			if err != nil {
				return nil, err
			}
			supportsThreading := n.Slack.Method == slack.MethodBotToken
			if supportsThreading {
				needsThreadStore = true
			}
			notifiers = append(notifiers, notifierInstance{
				name:              n.Name,
				notifier:          sn,
				supportsThreading: supportsThreading,
			})
		default:
			return nil, fmt.Errorf("handler: unknown notifier type %q", n.Type)
		}
	}
	if len(notifiers) == 0 {
		return nil, errors.New("handler: no notifiers configured")
	}

	var store threadstore.Store
	if needsThreadStore {
		// Threading (REQ-015/REQ-017) is only possible with bot token
		// delivery, since only chat.postMessage returns a message ts to
		// thread future replies against. One shared table serves every
		// notifier instance that needs it — threadstore.Key namespaces
		// each instance's rows.
		awsCfg, err := awsconfig.LoadDefaultConfig(context.Background())
		if err != nil {
			return nil, fmt.Errorf("load aws config: %w", err)
		}
		store = threadstore.NewDynamoDBStore(dynamodb.NewFromConfig(awsCfg), cfg.ThreadStoreTableName)
	}

	return &Handler{providers: providers, notifiers: notifiers, threadStore: store}, nil
}

// WebhookMeta extracts the event-type and signature values from the raw
// request headers and body, trying each configured provider instance's own
// header-extraction-and-verification pair together, never one instance's
// header format paired with a different instance's secret.
//
// This used to extract headers once globally (first provider whose header
// names matched, independent of whether its secret actually verified) and
// let Handle's own matchProvider try every secret against that one
// extracted value. That broke in practice: a real Forgejo webhook delivery
// also carries X-GitHub-Event/X-Hub-Signature-256 (and X-Gitea-*/X-Gogs-*)
// headers alongside its own X-Forgejo-* ones, for drop-in compatibility
// with tools expecting those formats. With a GitHub provider instance
// configured first, its header extraction matched first (wrong — it's a
// Forgejo delivery), handing Handle a GitHub-formatted signature string
// that was never going to verify against either secret: wrong secret for
// GitHub's own, and an unparseable "sha256="-prefixed string for Forgejo's
// hex-only verifier. Every instance's own (extract, verify) pair is now
// tried together so this can't happen regardless of configured order.
//
// If no instance's extraction-and-verification both succeed, falls back to
// the first instance whose header names matched at all (even though its
// secret didn't verify) rather than returning empty — this preserves the
// existing behavior where a delivery with a recognized header format but a
// wrong signature reaches Handle's matchProvider and produces
// ErrInvalidSignature (401), instead of looking like a totally unrecognized
// request (400) to the caller.
func (h *Handler) WebhookMeta(headers map[string]string, body []byte) (eventType, signature string) {
	var fallbackEventType, fallbackSignature string
	for _, pi := range h.providers {
		et, sig := pi.provider.WebhookMeta(headers)
		if et == "" || sig == "" {
			continue
		}
		if fallbackEventType == "" {
			fallbackEventType, fallbackSignature = et, sig
		}
		if pi.provider.VerifyWebhook(sig, body) {
			return et, sig
		}
	}
	return fallbackEventType, fallbackSignature
}

// Handle verifies and routes a single webhook delivery. eventType and
// signature are whatever WebhookMeta extracted from the request headers.
func (h *Handler) Handle(ctx context.Context, eventType, signature string, body []byte) error {
	pi, ok := h.matchProvider(signature, body)
	if !ok {
		return ErrInvalidSignature
	}

	evt, err := pi.provider.ParseEvent(eventType, body)
	if errors.Is(err, provider.ErrUnhandledEvent) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("parse event: %w", err)
	}
	if !pi.orgAllowlist[evt.RepoOwner] {
		return nil
	}

	switch evt.Kind {
	case provider.KindIssueComment:
		return h.handleIssueComment(ctx, pi, evt)
	case provider.KindPullRequestReview:
		return h.handlePullRequestReview(ctx, pi, evt)
	case provider.KindPullRequestReviewComment:
		return h.handlePullRequestReviewComment(ctx, pi, evt)
	case provider.KindPullRequest:
		return h.handlePullRequest(ctx, pi, evt)
	default:
		return nil
	}
}

// matchProvider finds which configured provider instance a delivery
// belongs to by trying each one's own webhook-signature verification in
// turn (first match wins) — each instance's secret is independent, so
// this doubles as both authentication and instance identification.
func (h *Handler) matchProvider(signature string, body []byte) (providerInstance, bool) {
	for _, pi := range h.providers {
		if pi.provider.VerifyWebhook(signature, body) {
			return pi, true
		}
	}
	return providerInstance{}, false
}

func (h *Handler) handleIssueComment(ctx context.Context, pi providerInstance, evt provider.Event) error {
	if evt.Action != "created" || !evt.IsPullRequestComment {
		return nil
	}
	// REQ-022 (extended): a self-authored comment still notifies, same as a
	// self-submitted review — the user wants a full Slack activity record,
	// including their own actions.

	client, err := pi.provider.Client(ctx, evt.AuthRef)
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

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, pr, pi.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, pi, evt.RepoOwner, evt.RepoName, pr, evt.SenderLogin, "commented", preview(evt.CommentBody), evt.CommentHTMLURL)
}

// handlePullRequestReviewComment handles inline comments on a specific line
// of a PR's diff — both a thread's first comment and any replies within it,
// since GitHub delivers both via this same event with no distinguishing
// action. Unlike handleIssueComment, the event already carries the full PR
// object, so no separate fetch is needed.
func (h *Handler) handlePullRequestReviewComment(ctx context.Context, pi providerInstance, evt provider.Event) error {
	if evt.Action != "created" {
		return nil
	}
	// REQ-022 (extended): a self-authored comment still notifies — see
	// handleIssueComment.
	if evt.PR.Draft { // REQ-005
		return nil
	}

	client, err := pi.provider.Client(ctx, evt.AuthRef)
	if err != nil {
		return err
	}

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, evt.PR, pi.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, pi, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, "commented", preview(evt.CommentBody), evt.CommentHTMLURL)
}

func (h *Handler) handlePullRequestReview(ctx context.Context, pi providerInstance, evt provider.Event) error {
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

	client, err := pi.provider.Client(ctx, evt.AuthRef)
	if err != nil {
		return err
	}

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, evt.PR, pi.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, pi, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, verb, detail, evt.ReviewHTMLURL)
}

func (h *Handler) handlePullRequest(ctx context.Context, pi providerInstance, evt provider.Event) error {
	if evt.Action == "edited" && evt.TitleChanged {
		// REQ-018: keep an existing thread header's title in sync. Not a
		// notification in its own right — no subscription check, no new
		// message — so it's handled entirely separately from the
		// action-determining switch below.
		return h.refreshThreadHeader(ctx, pi, evt.RepoOwner, evt.RepoName, evt.PR)
	}

	// "closed" here means closed-without-merging (abandoned) — a real merge
	// is also delivered as "closed" (with Merged == true) and already has
	// its own trigger below; excluding Merged here stops a merge from also
	// firing this one (REQ-021). REQ-020/REQ-021: subscription can't be
	// computed the normal way (REQ-001) for reopen/close — the PR hasn't
	// been commented/reviewed/committed on by this event itself — so an
	// already-existing thread stands in as proof of prior subscription
	// instead.
	if evt.Action == "reopened" || (evt.Action == "closed" && !evt.PR.Merged) {
		return h.notifyIfThreadExists(ctx, pi, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, evt.Action)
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

	client, err := pi.provider.Client(ctx, evt.AuthRef)
	if err != nil {
		return err
	}

	subscribed, err := provider.IsSubscribed(ctx, client, evt.RepoOwner, evt.RepoName, evt.PR, pi.username)
	if err != nil {
		return err
	}
	if !subscribed {
		return nil
	}

	return h.notify(ctx, pi, evt.RepoOwner, evt.RepoName, evt.PR, evt.SenderLogin, verb, "", url)
}

// notify sends "@senderLogin verb[: detail]" to every configured notifier
// instance, grouping it into the PR's thread (REQ-015) per-instance when
// that instance supports threading. The thread root is a generic header
// identifying the PR ("owner/repo#number (@author): Title"), posted once
// per notifier instance; every real notification for that PR, including
// the very first one, is a plain threaded reply under that instance's own
// header. A notifier instance that can't thread (incoming webhook) instead
// gets one flat message per notification combining the header and action.
//
// verb is always present ("commented", "approved the PR", ...); detail is
// the optional freeform comment/review body preview. url is the permalink
// to the specific comment/review, when the event carries one (comments
// and reviews always do; merges and label changes never do) — if
// present, the notifier renders verb as a link to it. Each notifier
// instance formats header/action/flat-message text in its own markup
// (internal/notifier.Notifier's Format* methods) — handler.go never
// constructs destination-specific markup itself.
//
// If one notifier instance's Send fails while others succeed, this still
// returns an error (triggering the provider's webhook retry) rather than
// swallowing the partial failure — consistent with this project's
// standing preference for a complete activity record over silently
// dropping something, at the cost of already-successful instances
// possibly receiving a duplicate message on retry.
func (h *Handler) notify(ctx context.Context, pi providerInstance, owner, repo string, pr *provider.PullRequest, senderLogin, verb, detail, url string) error {
	var errs []error
	for _, ni := range h.notifiers {
		header := ni.notifier.FormatHeader(pr.HTMLURL, owner, repo, pr.Number, pr.Author.Login, pr.Title)
		actionLine := ni.notifier.FormatAction(senderLogin, verb, url, detail)
		if err := h.sendToNotifier(ctx, pi, ni, owner, repo, pr, header, actionLine); err != nil {
			errs = append(errs, fmt.Errorf("notifier %q: %w", ni.name, err))
		}
	}
	return errors.Join(errs...)
}

func (h *Handler) sendToNotifier(ctx context.Context, pi providerInstance, ni notifierInstance, owner, repo string, pr *provider.PullRequest, header, actionLine string) error {
	if !ni.supportsThreading {
		_, err := ni.notifier.Send(ctx, ni.notifier.FormatFlatMessage(header, actionLine), "")
		return err
	}

	threadTS, err := h.threadOrHeaderTS(ctx, pi, ni, owner, repo, pr, header)
	if err != nil {
		return err
	}

	_, err = ni.notifier.Send(ctx, actionLine, threadTS)
	return err
}

// threadOrHeaderTS returns the existing thread ts for a PR in ni's own
// thread store namespace, or creates the thread by posting header and
// returns its ts.
func (h *Handler) threadOrHeaderTS(ctx context.Context, pi providerInstance, ni notifierInstance, owner, repo string, pr *provider.PullRequest, header string) (string, error) {
	key := threadstore.Key(pi.name, ni.name, owner, repo, pr.Number)

	ts, found, err := h.threadStore.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("look up thread for %s: %w", key, err)
	}
	if found {
		return ts, nil
	}

	result, err := ni.notifier.Send(ctx, header, "")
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
// every threading-capable notifier instance's thread header to match, for
// whichever of them already has a thread for it. If no thread exists yet
// in a given instance — the PR was never subscribed-and-notified there, or
// that instance uses incoming-webhook delivery, which has no headers to
// keep in sync since every flat message rebuilds its header fresh — that
// instance is a silent no-op, not an error.
func (h *Handler) refreshThreadHeader(ctx context.Context, pi providerInstance, owner, repo string, pr *provider.PullRequest) error {
	if h.threadStore == nil {
		return nil
	}

	var errs []error
	for _, ni := range h.notifiers {
		if !ni.supportsThreading {
			continue
		}
		key := threadstore.Key(pi.name, ni.name, owner, repo, pr.Number)
		ts, found, err := h.threadStore.Get(ctx, key)
		if err != nil {
			errs = append(errs, fmt.Errorf("look up thread for %s: %w", key, err))
			continue
		}
		if !found {
			continue
		}
		header := ni.notifier.FormatHeader(pr.HTMLURL, owner, repo, pr.Number, pr.Author.Login, pr.Title)
		if err := ni.notifier.Update(ctx, ts, header); err != nil {
			errs = append(errs, fmt.Errorf("notifier %q: %w", ni.name, err))
		}
	}
	return errors.Join(errs...)
}

// notifyIfThreadExists implements REQ-020/REQ-021: for a "reopened" or a
// closed-without-merging pull_request event, REQ-001's normal subscription
// check doesn't apply — the event itself is neither an authorship, commit,
// review, nor comment — so an already-existing thread for this PR, in any
// threading-capable notifier instance, stands in as proof the user was
// subscribed before this event. No thread anywhere means the user was
// never notified about this PR, and reopening or closing it alone
// shouldn't newly subscribe them, so this is a silent no-op rather than
// falling back to REQ-001's live API check. This only applies to
// bot-token delivery (REQ-015/REQ-016) — incoming-webhook delivery has no
// thread store to check existence against, so it's always a no-op there,
// consistent with REQ-018's treatment of the same delivery method.
func (h *Handler) notifyIfThreadExists(ctx context.Context, pi providerInstance, owner, repo string, pr *provider.PullRequest, senderLogin, action string) error {
	if pr.Draft { // REQ-005
		return nil
	}
	if !h.anyThreadExists(ctx, pi, owner, repo, pr.Number) {
		return nil
	}

	verb := "reopened the PR"
	if action == "closed" {
		verb = "closed the PR"
	}

	return h.notify(ctx, pi, owner, repo, pr, senderLogin, verb, "", "")
}

func (h *Handler) anyThreadExists(ctx context.Context, pi providerInstance, owner, repo string, number int) bool {
	if h.threadStore == nil {
		return false
	}
	for _, ni := range h.notifiers {
		if !ni.supportsThreading {
			continue
		}
		key := threadstore.Key(pi.name, ni.name, owner, repo, number)
		_, found, err := h.threadStore.Get(ctx, key)
		if err == nil && found {
			return true
		}
	}
	return false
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
