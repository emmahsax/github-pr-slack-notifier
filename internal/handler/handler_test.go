package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emmahsax/pr-notifier/internal/notifier/slack"
	"github.com/emmahsax/pr-notifier/internal/provider"
	"github.com/emmahsax/pr-notifier/internal/provider/forgejo"
	"github.com/emmahsax/pr-notifier/internal/provider/github"
	"github.com/emmahsax/pr-notifier/internal/webhook"
)

const testSecret = "test-webhook-secret"

// fakeGitHubProvider implements provider.Provider against the real
// github.ParseEvent/WebhookMeta functions and webhook.VerifySignature, but
// bypasses the real JWT/installation-token exchange — mirroring the
// previous installationFor test seam — in favor of a direct client pointed
// at a fake GitHub API server.
type fakeGitHubProvider struct {
	clientBaseURL string
}

func (f *fakeGitHubProvider) Name() string { return "github-fake" }

func (f *fakeGitHubProvider) WebhookMeta(headers map[string]string) (string, string) {
	return github.WebhookMeta(headers)
}

func (f *fakeGitHubProvider) VerifyWebhook(signature string, body []byte) bool {
	return webhook.VerifySignature(testSecret, signature, body)
}

func (f *fakeGitHubProvider) ParseEvent(eventType string, body []byte) (provider.Event, error) {
	return github.ParseEvent(eventType, body)
}

func (f *fakeGitHubProvider) Client(ctx context.Context, authRef string) (provider.Client, error) {
	return github.NewInstallationClient("fake-token", github.WithBaseURL(f.clientBaseURL)), nil
}

const testForgejoSecret = "test-forgejo-webhook-secret"

// fakeForgejoProvider mirrors fakeGitHubProvider, against the real
// forgejo.ParseEvent/WebhookMeta functions and webhook.VerifySignatureHex.
type fakeForgejoProvider struct {
	clientBaseURL string
}

func (f *fakeForgejoProvider) Name() string { return "forgejo-fake" }

func (f *fakeForgejoProvider) WebhookMeta(headers map[string]string) (string, string) {
	return forgejo.WebhookMeta(headers)
}

func (f *fakeForgejoProvider) VerifyWebhook(signature string, body []byte) bool {
	return webhook.VerifySignatureHex(testForgejoSecret, signature, body)
}

func (f *fakeForgejoProvider) ParseEvent(eventType string, body []byte) (provider.Event, error) {
	return forgejo.ParseEvent(eventType, body)
}

func (f *fakeForgejoProvider) Client(ctx context.Context, authRef string) (provider.Client, error) {
	return forgejo.NewClient(ctx, f.clientBaseURL, "fake-token")
}

func signHex(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// newForgejoTestEnv wires a Handler against a fake Forgejo API server and a
// fake Slack incoming webhook, mirroring newTestEnv.
func newForgejoTestEnv(t *testing.T, ghMux *http.ServeMux) *testEnv {
	t.Helper()

	ghServer := httptest.NewServer(ghMux)
	t.Cleanup(ghServer.Close)

	env := &testEnv{}
	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		env.sent = append(env.sent, body.Text)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(slackServer.Close)

	notifier, err := slack.New(slack.Config{Method: slack.MethodIncomingWebhook, WebhookURL: slackServer.URL})
	if err != nil {
		t.Fatalf("slack.New() error = %v", err)
	}

	env.handler = &Handler{
		providers: []providerInstance{{
			name:         "forgejo",
			provider:     &fakeForgejoProvider{clientBaseURL: ghServer.URL},
			username:     "emmahsax",
			orgAllowlist: map[string]bool{"acme": true},
		}},
		notifiers: []notifierInstance{{name: "slack", notifier: notifier}},
	}
	return env
}

// testEnv wires a Handler against a fake GitHub API server and a fake
// Slack incoming webhook, recording every notification text sent.
type testEnv struct {
	handler *Handler
	sent    []string
}

func newTestEnv(t *testing.T, pr provider.PullRequest, commits []provider.Commit, reviews []provider.Review, issueComments, reviewComments []provider.Comment) *testEnv {
	t.Helper()

	ghMux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, pr) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, commits) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/reviews", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, reviews) })
	ghMux.HandleFunc("/repos/acme/widgets/issues/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, issueComments) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, reviewComments) })
	ghServer := httptest.NewServer(ghMux)
	t.Cleanup(ghServer.Close)

	env := &testEnv{}
	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		env.sent = append(env.sent, body.Text)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(slackServer.Close)

	notifier, err := slack.New(slack.Config{Method: slack.MethodIncomingWebhook, WebhookURL: slackServer.URL})
	if err != nil {
		t.Fatalf("slack.New() error = %v", err)
	}

	h := &Handler{
		providers: []providerInstance{{
			name:         "github",
			provider:     &fakeGitHubProvider{clientBaseURL: ghServer.URL},
			username:     "emmahsax",
			orgAllowlist: map[string]bool{"acme": true},
		}},
		notifiers: []notifierInstance{{name: "slack", notifier: notifier}},
	}

	env.handler = h
	return env
}

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestHandle_RejectsInvalidSignature(t *testing.T) {
	env := newTestEnv(t, provider.PullRequest{Number: 42, Author: provider.User{Login: "emmahsax"}}, nil, nil, nil, nil)
	body := []byte(`{"action":"created"}`)

	err := env.handler.Handle(context.Background(), "issue_comment", "sha256=deadbeef", body)
	if !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no Slack notification, got %v", env.sent)
	}
}

func TestHandle_IssueComment_AuthoredAndSubscribed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "I like this!", "html_url": "https://github.com/acme/widgets/pull/42#issuecomment-999"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* <https://github.com/acme/widgets/pull/42#issuecomment-999|commented>: I like this!"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

func TestHandle_IssueComment_DraftPRSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: true, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for draft PR, got %v", env.sent)
	}
}

func TestHandle_IssueComment_NotSubscribedSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "someone-else"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification when not subscribed (review-requested/mentioned don't count), got %v", env.sent)
	}
}

// REQ-022 (extended): a self-authored comment still notifies, like a
// self-submitted review — a full activity record, not a self-exclusion.
func TestHandle_IssueComment_OwnCommentStillNotifies(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "emmahsax"}, "body": "noting this for later", "html_url": "https://github.com/acme/widgets/pull/42#issuecomment-999"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification about your own comment, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@emmahsax* <https://github.com/acme/widgets/pull/42#issuecomment-999|commented>: noting this for later"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

func TestHandle_IssueComment_OrgNotAllowlisted(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}},
		"repository": {"name": "widgets", "owner": {"login": "other-org"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a non-allowlisted org, got %v", env.sent)
	}
}

// --- pull_request_review_comment: inline diff comments, including replies
// within a review-comment thread (GitHub delivers both the same way) ---

func TestHandle_PullRequestReviewComment_AuthoredAndSubscribed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"comment": {"user": {"login": "reviewer1"}, "body": "nit: rename this", "html_url": "https://github.com/acme/widgets/pull/42#discussion_r123456"},
		"pull_request": {"number": 42, "draft": false, "title": "Add widget support", "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* <https://github.com/acme/widgets/pull/42#discussion_r123456|commented>: nit: rename this"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

func TestHandle_PullRequestReviewComment_DraftPRSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"comment": {"user": {"login": "reviewer1"}, "body": "nit"},
		"pull_request": {"number": 42, "draft": true, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for draft PR, got %v", env.sent)
	}
}

func TestHandle_PullRequestReviewComment_NotSubscribedSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "someone-else"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"comment": {"user": {"login": "reviewer1"}, "body": "nit"},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "someone-else"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification when not subscribed, got %v", env.sent)
	}
}

// REQ-022 (extended): a self-authored inline comment still notifies.
func TestHandle_PullRequestReviewComment_OwnCommentStillNotifies(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"comment": {"user": {"login": "emmahsax"}, "body": "nit: rename this", "html_url": "https://github.com/acme/widgets/pull/42#discussion_r123456"},
		"pull_request": {"number": 42, "draft": false, "title": "Add widget support", "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification about your own comment, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@emmahsax* <https://github.com/acme/widgets/pull/42#discussion_r123456|commented>: nit: rename this"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

func TestHandle_PullRequestReviewComment_OrgNotAllowlisted(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"comment": {"user": {"login": "reviewer1"}, "body": "nit"},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "other-org"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a non-allowlisted org, got %v", env.sent)
	}
}

func TestHandle_PullRequestReviewComment_NonCreatedActionIgnored(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "edited",
		"comment": {"user": {"login": "reviewer1"}, "body": "nit (edited)"},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a non-created action (e.g. edited), got %v", env.sent)
	}
}

func TestHandle_PullRequestReview_Approved(t *testing.T) {
	env := newTestEnv(t, provider.PullRequest{}, nil, nil, nil, nil)

	body := []byte(`{
		"action": "submitted",
		"review": {"state": "approved", "user": {"login": "reviewer1"}},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
	}
}

// CON-001: a review submitted with state "commented" is treated as
// equivalent to a plain comment notification, not ignored.
func TestHandle_PullRequestReview_Commented(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "submitted",
		"review": {"state": "commented", "user": {"login": "reviewer1"}, "body": "Left some notes", "html_url": "https://github.com/acme/widgets/pull/42#pullrequestreview-555"},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* <https://github.com/acme/widgets/pull/42#pullrequestreview-555|commented>: Left some notes"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

// A "commented" review with no summary text is the wrapper GitHub creates
// when someone adds inline comments without also writing a review summary
// — those inline comments already get their own pull_request_review_comment
// notifications, so this bare wrapper must not also notify.
func TestHandle_PullRequestReview_CommentedWithEmptyBodySuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "submitted",
		"review": {"state": "commented", "user": {"login": "reviewer1"}, "body": ""},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a contentless 'commented' review, got %v", env.sent)
	}
}

// A whitespace-only body must be treated the same as truly empty.
func TestHandle_PullRequestReview_CommentedWithWhitespaceOnlyBodySuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "submitted",
		"review": {"state": "commented", "user": {"login": "reviewer1"}, "body": "  \n  "},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a whitespace-only 'commented' review, got %v", env.sent)
	}
}

// Unlike "commented", an empty body on "approved"/"changes_requested" must
// still notify — the verdict itself is the content.
func TestHandle_PullRequestReview_ApprovedWithEmptyBodyStillNotifies(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "submitted",
		"review": {"state": "approved", "user": {"login": "reviewer1"}, "body": ""},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification for an approval even with no body, got %d: %v", len(env.sent), env.sent)
	}
}

// REQ-022: unlike comments and commits, a self-submitted review still
// notifies — the user wants a Slack record of their own review verdicts.
func TestHandle_PullRequestReview_OwnReviewStillNotifies(t *testing.T) {
	reviews := []provider.Review{{User: provider.User{Login: "emmahsax"}}}
	env := newTestEnv(t, provider.PullRequest{}, nil, reviews, nil, nil)

	body := []byte(`{
		"action": "submitted",
		"review": {"state": "approved", "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42#pullrequestreview-1"},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "someone-else"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification about your own review, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@someone-else):* Add widget support\n> *@emmahsax* <https://github.com/acme/widgets/pull/42#pullrequestreview-1|approved the PR>"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

// CON-001's empty-body suppression for a contentless "commented" review
// applies regardless of who submitted it, including the user themself.
func TestHandle_PullRequestReview_OwnCommentedWithEmptyBodySuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "someone-else"}}
	reviews := []provider.Review{{User: provider.User{Login: "emmahsax"}}}
	env := newTestEnv(t, pr, nil, reviews, nil, nil)

	body := []byte(`{
		"action": "submitted",
		"review": {"state": "commented", "user": {"login": "emmahsax"}, "body": ""},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "someone-else"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request_review", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for your own contentless 'commented' review, got %v", env.sent)
	}
}

func TestHandle_PullRequest_Merged_NotifiesAuthorRegardlessOfMerger(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "closed",
		"pull_request": {"number": 42, "draft": false, "merged": true, "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification for merged PR, got %d: %v", len(env.sent), env.sent)
	}
	// No html_url exists for a merge event, so the verb must stay plain text, not a link.
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* merged the PR"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

func TestHandle_PullRequest_CommentAfterMergeStillSubscribed(t *testing.T) {
	// REQ-011: a merged PR remains eligible for further comment notifications.
	pr := provider.PullRequest{Number: 42, Draft: false, Merged: true, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification for post-merge comment, got %d: %v", len(env.sent), env.sent)
	}
}

func TestHandle_PullRequest_Labeled(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "labeled",
		"label": {"name": "needs-review"},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification for labeled PR, got %d: %v", len(env.sent), env.sent)
	}
}

func TestHandle_PullRequest_LabeledDraftSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: true, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "labeled",
		"label": {"name": "needs-review"},
		"pull_request": {"number": 42, "draft": true, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a labeled draft PR, got %v", env.sent)
	}
}

func TestHandle_PullRequest_Unlabeled(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "unlabeled",
		"label": {"name": "needs-review"},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification for unlabeled PR, got %d: %v", len(env.sent), env.sent)
	}
}

func TestHandle_PullRequest_UnlabeledDraftSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: true, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "unlabeled",
		"label": {"name": "needs-review"},
		"pull_request": {"number": 42, "draft": true, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for an unlabeled draft PR, got %v", env.sent)
	}
}

func TestHandle_PullRequest_Synchronize_NotifiesWithCommitLink(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "synchronize",
		"after": "abc123def456",
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://github.com/acme/widgets"},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification for a pushed commit, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* <https://github.com/acme/widgets/commit/abc123def456|pushed a commit>"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

func TestHandle_PullRequest_Synchronize_DraftSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: true, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	body := []byte(`{
		"action": "synchronize",
		"after": "abc123def456",
		"pull_request": {"number": 42, "draft": true, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://github.com/acme/widgets"},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a commit pushed to a draft PR, got %v", env.sent)
	}
}

// REQ-022 (extended): a self-pushed commit still notifies — the user wants
// a full activity record regardless of who performed the action.
func TestHandle_PullRequest_Synchronize_OwnCommitStillNotifies(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "someone-else"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	commits := []provider.Commit{{Author: &provider.User{Login: "emmahsax"}}}
	env := newTestEnv(t, pr, commits, nil, nil, nil)

	body := []byte(`{
		"action": "synchronize",
		"after": "abc123def456",
		"pull_request": {"number": 42, "draft": false, "user": {"login": "someone-else"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://github.com/acme/widgets"},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification about your own pushed commit, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@someone-else):* Add widget support\n> *@emmahsax* <https://github.com/acme/widgets/commit/abc123def456|pushed a commit>"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

func TestHandle_UnknownEventTypeIgnored(t *testing.T) {
	env := newTestEnv(t, provider.PullRequest{}, nil, nil, nil, nil)
	body := []byte(`{}`)

	if err := env.handler.Handle(context.Background(), "star", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for an unhandled event type, got %v", env.sent)
	}
}

// --- threading (bot token delivery) ---

type fakeThreadStore struct {
	data map[string]string
}

func newFakeThreadStore() *fakeThreadStore {
	return &fakeThreadStore{data: map[string]string{}}
}

func (f *fakeThreadStore) Get(ctx context.Context, key string) (string, bool, error) {
	ts, ok := f.data[key]
	return ts, ok, nil
}

func (f *fakeThreadStore) Put(ctx context.Context, key, ts string) error {
	f.data[key] = ts
	return nil
}

type sentMessage struct {
	text     string
	threadTS string
}

type sentUpdate struct {
	ts   string
	text string
}

// newBotTokenTestEnv wires a Handler for bot-token delivery with an
// in-memory thread store, backed by a fake Slack API that assigns each new
// (non-reply) message an incrementing timestamp, mimicking real Slack, and
// separately records chat.update calls (identified by a non-empty "ts" in
// the request body, which only chat.update sends).
func newBotTokenTestEnv(t *testing.T, pr provider.PullRequest) (*Handler, *[]sentMessage, *[]sentUpdate) {
	t.Helper()

	ghMux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, pr) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Commit{}) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/reviews", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Review{}) })
	ghMux.HandleFunc("/repos/acme/widgets/issues/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Comment{}) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Comment{}) })
	ghServer := httptest.NewServer(ghMux)
	t.Cleanup(ghServer.Close)

	var sent []sentMessage
	var updates []sentUpdate
	var tsCounter int
	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text     string `json:"text"`
			ThreadTS string `json:"thread_ts"`
			TS       string `json:"ts"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		if body.TS != "" {
			updates = append(updates, sentUpdate{ts: body.TS, text: body.Text})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}

		sent = append(sent, sentMessage{text: body.Text, threadTS: body.ThreadTS})
		ts := body.ThreadTS
		if ts == "" {
			tsCounter++
			ts = fmt.Sprintf("1000.%04d", tsCounter)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": ts})
	}))
	t.Cleanup(slackServer.Close)

	notifier, err := slack.NewForTesting(slack.Config{Method: slack.MethodBotToken, BotToken: "xoxb-1", Target: "C123"}, slackServer.URL, slackServer.URL)
	if err != nil {
		t.Fatalf("slack.NewForTesting() error = %v", err)
	}

	h := &Handler{
		providers: []providerInstance{{
			name:         "github",
			provider:     &fakeGitHubProvider{clientBaseURL: ghServer.URL},
			username:     "emmahsax",
			orgAllowlist: map[string]bool{"acme": true},
		}},
		notifiers:   []notifierInstance{{name: "slack", notifier: notifier, supportsThreading: true}},
		threadStore: newFakeThreadStore(),
	}

	return h, &sent, &updates
}

func TestNotify_Threading_RootHasLinkAndReplyDoesNot(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sent, _ := newBotTokenTestEnv(t, pr)

	firstComment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, firstComment), firstComment); err != nil {
		t.Fatalf("Handle() first comment error = %v", err)
	}

	secondComment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer2"}, "body": "second"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer2"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, secondComment), secondComment); err != nil {
		t.Fatalf("Handle() second comment error = %v", err)
	}

	if len(*sent) != 3 {
		t.Fatalf("expected 3 messages (header + 2 replies), got %d: %+v", len(*sent), *sent)
	}

	header := (*sent)[0]
	if header.threadTS != "" {
		t.Errorf("expected header message to have no thread_ts, got %q", header.threadTS)
	}
	if header.text != "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add widget support" {
		t.Errorf("header text = %q", header.text)
	}

	firstReply := (*sent)[1]
	if firstReply.threadTS != "1000.0001" {
		t.Errorf("expected first reply to thread against the header's ts, got %q", firstReply.threadTS)
	}
	if strings.Contains(firstReply.text, "http") {
		t.Errorf("expected threaded reply to omit the PR link, got %q", firstReply.text)
	}
	if firstReply.text != "*@reviewer1* commented: first" {
		t.Errorf("first reply text = %q", firstReply.text)
	}

	secondReply := (*sent)[2]
	if secondReply.threadTS != "1000.0001" {
		t.Errorf("expected second reply to thread against the same header ts, got %q", secondReply.threadTS)
	}
	if secondReply.text != "*@reviewer2* commented: second" {
		t.Errorf("second reply text = %q", secondReply.text)
	}
}

// --- title-change thread header refresh (REQ-018) ---

func TestHandle_PullRequestTitleEdited_UpdatesExistingThreadHeader(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sent, updates := newBotTokenTestEnv(t, pr)

	comment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, comment), comment); err != nil {
		t.Fatalf("Handle() comment error = %v", err)
	}
	if len(*sent) != 2 {
		t.Fatalf("expected header + reply from the setup comment, got %d: %+v", len(*sent), *sent)
	}

	edited := []byte(`{
		"action": "edited",
		"changes": {"title": {"from": "Add widget support"}},
		"pull_request": {"number": 42, "draft": false, "title": "Add much better widget support", "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, edited), edited); err != nil {
		t.Fatalf("Handle() edited error = %v", err)
	}

	if len(*sent) != 2 {
		t.Errorf("expected no new Send() calls from a title edit, got %d: %+v", len(*sent), *sent)
	}
	if len(*updates) != 1 {
		t.Fatalf("expected 1 chat.update call, got %d: %+v", len(*updates), *updates)
	}
	if (*updates)[0].ts != "1000.0001" {
		t.Errorf("update ts = %q, want the header's ts 1000.0001", (*updates)[0].ts)
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add much better widget support"
	if (*updates)[0].text != want {
		t.Errorf("update text = %q, want %q", (*updates)[0].text, want)
	}
}

func TestHandle_PullRequestTitleEdited_NoThreadYet_NoOp(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sent, updates := newBotTokenTestEnv(t, pr)

	edited := []byte(`{
		"action": "edited",
		"changes": {"title": {"from": "Add widget support"}},
		"pull_request": {"number": 42, "draft": false, "title": "New title", "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, edited), edited); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(*sent) != 0 || len(*updates) != 0 {
		t.Errorf("expected no messages when no thread exists yet, got sent=%v updates=%v", *sent, *updates)
	}
}

// --- reopened / closed-without-merge (FUT-003): thread existence stands in
// for REQ-001's normal subscription check, since neither event is itself an
// authorship/commit/review/comment action ---

func TestHandle_PullRequestReopened_ThreadExistsAndNonDraft_Notifies(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sent, _ := newBotTokenTestEnv(t, pr)

	comment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, comment), comment); err != nil {
		t.Fatalf("Handle() setup comment error = %v", err)
	}
	if len(*sent) != 2 {
		t.Fatalf("expected header + reply from the setup comment, got %d: %+v", len(*sent), *sent)
	}

	reopened := []byte(`{
		"action": "reopened",
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, reopened), reopened); err != nil {
		t.Fatalf("Handle() reopened error = %v", err)
	}

	if len(*sent) != 3 {
		t.Fatalf("expected 1 new notification for the reopen, got %d total: %+v", len(*sent), *sent)
	}
	reply := (*sent)[2]
	if reply.threadTS != "1000.0001" {
		t.Errorf("expected reopen notification threaded against the existing header, got %q", reply.threadTS)
	}
	if reply.text != "*@reviewer1* reopened the PR" {
		t.Errorf("reopen notification text = %q", reply.text)
	}
}

func TestHandle_PullRequestReopened_NoExistingThread_NoOp(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	h, sent, _ := newBotTokenTestEnv(t, pr)

	reopened := []byte(`{
		"action": "reopened",
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, reopened), reopened); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(*sent) != 0 {
		t.Errorf("expected no notification when reopening a PR with no existing thread (never subscribed), got %+v", *sent)
	}
}

func TestHandle_PullRequestReopened_DraftSuppressed(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sent, _ := newBotTokenTestEnv(t, pr)

	comment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, comment), comment); err != nil {
		t.Fatalf("Handle() setup comment error = %v", err)
	}

	reopened := []byte(`{
		"action": "reopened",
		"pull_request": {"number": 42, "draft": true, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, reopened), reopened); err != nil {
		t.Fatalf("Handle() reopened error = %v", err)
	}
	if len(*sent) != 2 {
		t.Errorf("expected no new notification for a PR reopened into draft, got %d total: %+v", len(*sent), *sent)
	}
}

func TestHandle_PullRequestClosedWithoutMerge_ThreadExistsAndNonDraft_Notifies(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sent, _ := newBotTokenTestEnv(t, pr)

	comment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, comment), comment); err != nil {
		t.Fatalf("Handle() setup comment error = %v", err)
	}
	if len(*sent) != 2 {
		t.Fatalf("expected header + reply from the setup comment, got %d: %+v", len(*sent), *sent)
	}

	closed := []byte(`{
		"action": "closed",
		"pull_request": {"number": 42, "draft": false, "merged": false, "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, closed), closed); err != nil {
		t.Fatalf("Handle() closed error = %v", err)
	}

	if len(*sent) != 3 {
		t.Fatalf("expected 1 new notification for the close, got %d total: %+v", len(*sent), *sent)
	}
	reply := (*sent)[2]
	if reply.text != "*@reviewer1* closed the PR" {
		t.Errorf("close notification text = %q", reply.text)
	}
}

func TestHandle_PullRequestClosedWithoutMerge_NoExistingThread_NoOp(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	h, sent, _ := newBotTokenTestEnv(t, pr)

	closed := []byte(`{
		"action": "closed",
		"pull_request": {"number": 42, "draft": false, "merged": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, closed), closed); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(*sent) != 0 {
		t.Errorf("expected no notification when closing a PR with no existing thread (never subscribed), got %+v", *sent)
	}
}

func TestHandle_PullRequestMerged_DoesNotAlsoFireClosedNotification(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sent, _ := newBotTokenTestEnv(t, pr)

	comment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, comment), comment); err != nil {
		t.Fatalf("Handle() setup comment error = %v", err)
	}
	if len(*sent) != 2 {
		t.Fatalf("expected header + reply from the setup comment, got %d: %+v", len(*sent), *sent)
	}

	merged := []byte(`{
		"action": "closed",
		"pull_request": {"number": 42, "draft": false, "merged": true, "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, merged), merged); err != nil {
		t.Fatalf("Handle() merged error = %v", err)
	}

	if len(*sent) != 3 {
		t.Fatalf("expected exactly 1 new notification (merge, not also a close), got %d total: %+v", len(*sent), *sent)
	}
	reply := (*sent)[2]
	if reply.text != "*@reviewer1* merged the PR" {
		t.Errorf("expected only the merge notification, got %q", reply.text)
	}
}

func TestHandle_PullRequestReopened_FlatDeliveryNoOp(t *testing.T) {
	// Incoming-webhook delivery has no thread store, so there's no way to
	// tell whether the user was ever subscribed — always a silent no-op,
	// same treatment as REQ-018's title-refresh for this delivery method.
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	reopened := []byte(`{
		"action": "reopened",
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, reopened), reopened); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no message for incoming-webhook delivery (no thread store), got %v", env.sent)
	}
}

func TestHandle_PullRequestEdited_NonTitleChange_Ignored(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	edited := []byte(`{
		"action": "edited",
		"changes": {"base": {"ref": {"from": "main"}}},
		"pull_request": {"number": 42, "draft": false, "title": "Add widget support", "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)
	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, edited), edited); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification for a non-title edit, got %v", env.sent)
	}
}

func TestHandle_PullRequestTitleEdited_FlatDeliveryNoOp(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newTestEnv(t, pr, nil, nil, nil, nil)

	edited := []byte(`{
		"action": "edited",
		"changes": {"title": {"from": "Add widget support"}},
		"pull_request": {"number": 42, "draft": false, "title": "New title", "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)
	if err := env.handler.Handle(context.Background(), "pull_request", sign(testSecret, edited), edited); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no message for incoming-webhook delivery (no header to refresh), got %v", env.sent)
	}
}

func TestPreview(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"collapses newlines and repeated whitespace", "line one\n\nline   two", "line one line two"},
		{"short text unchanged", "hello", "hello"},
		{"truncates long text", strings.Repeat("a", previewMaxLen+50), strings.Repeat("a", previewMaxLen) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := preview(tt.in); got != tt.want {
				t.Errorf("preview() = %q, want %q", got, tt.want)
			}
		})
	}
}

// --- Forgejo provider: issue_comment collapses general + inline comments
// into one wire event, with the PR already embedded (unlike GitHub's,
// which never embeds it) ---

func TestHandle_Forgejo_IssueComment_OnPullRequest_NoFetchNeeded(t *testing.T) {
	// No routes registered at all: the PR is embedded in the payload and
	// its author matches h.username, so IsSubscribed's first check (author
	// == username) short-circuits before any REST call — if the handler
	// mistakenly re-fetched the PR or hit the subscription-check
	// endpoints, this empty mux would 404 and fail the test.
	env := newForgejoTestEnv(t, http.NewServeMux())

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
		"comment": {"body": "nice", "html_url": "https://forgejo.example.com/acme/widgets/pulls/42#issuecomment-5", "user": {"login": "reviewer1"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://forgejo.example.com/acme/widgets"},
		"sender": {"login": "reviewer1"},
		"is_pull": true
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", signHex(testForgejoSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://forgejo.example.com/acme/widgets/pulls/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* <https://forgejo.example.com/acme/widgets/pulls/42#issuecomment-5|commented>: nice"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

// --- Forgejo provider: review verdicts arrive as three distinct wire
// events (no separate review.state field like GitHub's) ---

func TestHandle_Forgejo_ReviewVerdicts(t *testing.T) {
	tests := []struct {
		eventType string
		wantVerb  string
	}{
		{"pull_request_approved", "approved the PR"},
		{"pull_request_rejected", "requested changes"},
		{"pull_request_comment", "commented"},
	}

	for _, tt := range tests {
		t.Run(tt.eventType, func(t *testing.T) {
			env := newForgejoTestEnv(t, http.NewServeMux())

			body := []byte(`{
				"action": "reviewed",
				"number": 42,
				"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
				"repository": {"name": "widgets", "owner": {"login": "acme"}},
				"sender": {"login": "reviewer1"},
				"review": {"type": "` + tt.eventType + `", "content": "Looks good"}
			}`)

			if err := env.handler.Handle(context.Background(), tt.eventType, signHex(testForgejoSecret, body), body); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if len(env.sent) != 1 {
				t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
			}
			// No review.html_url in Forgejo's payload, so the verb must
			// stay plain text, not a link.
			want := fmt.Sprintf("*<https://forgejo.example.com/acme/widgets/pulls/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* %s: Looks good", tt.wantVerb)
			if env.sent[0] != want {
				t.Errorf("notification text = %q, want %q", env.sent[0], want)
			}
		})
	}
}

// --- Forgejo provider: "synchronized" has no commit-SHA field at all, so
// the notification must render as plain text, not a broken commit link ---

func TestHandle_Forgejo_Synchronized_NoCommitLink(t *testing.T) {
	env := newForgejoTestEnv(t, http.NewServeMux())

	body := []byte(`{
		"action": "synchronized",
		"number": 42,
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://forgejo.example.com/acme/widgets"},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", signHex(testForgejoSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://forgejo.example.com/acme/widgets/pulls/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* pushed a commit"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q (no commit link — Forgejo provides no SHA)", env.sent[0], want)
	}
}

// --- Forgejo provider: label changes carry no label name or direction at
// all, so the notification is deliberately generic rather than dropped ---

func TestHandle_Forgejo_LabelUpdated_GenericNotification(t *testing.T) {
	env := newForgejoTestEnv(t, http.NewServeMux())

	body := []byte(`{
		"action": "label_updated",
		"number": 42,
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "pull_request", signHex(testForgejoSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification, got %d: %v", len(env.sent), env.sent)
	}
	want := "*<https://forgejo.example.com/acme/widgets/pulls/42|acme/widgets#42> (@emmahsax):* Add widget support\n> *@reviewer1* updated the PR's labels"
	if env.sent[0] != want {
		t.Errorf("notification text = %q, want %q", env.sent[0], want)
	}
}

// --- Multi-instance providers: GitHub and Forgejo watched simultaneously ---

// newMultiProviderTestEnv wires a Handler with both a fake GitHub provider
// instance and a fake Forgejo provider instance configured at once,
// delivering to a single flat (incoming-webhook) Slack notifier.
func newMultiProviderTestEnv(t *testing.T, ghPR provider.PullRequest, forgejoMux *http.ServeMux) *testEnv {
	t.Helper()

	ghMux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, ghPR) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Commit{}) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/reviews", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Review{}) })
	ghMux.HandleFunc("/repos/acme/widgets/issues/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Comment{}) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Comment{}) })
	ghServer := httptest.NewServer(ghMux)
	t.Cleanup(ghServer.Close)

	forgejoServer := httptest.NewServer(forgejoMux)
	t.Cleanup(forgejoServer.Close)

	env := &testEnv{}
	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		env.sent = append(env.sent, body.Text)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(slackServer.Close)

	notifier, err := slack.New(slack.Config{Method: slack.MethodIncomingWebhook, WebhookURL: slackServer.URL})
	if err != nil {
		t.Fatalf("slack.New() error = %v", err)
	}

	env.handler = &Handler{
		providers: []providerInstance{
			{
				name:         "github",
				provider:     &fakeGitHubProvider{clientBaseURL: ghServer.URL},
				username:     "emmahsax",
				orgAllowlist: map[string]bool{"acme": true},
			},
			{
				name:         "forgejo",
				provider:     &fakeForgejoProvider{clientBaseURL: forgejoServer.URL},
				username:     "emmahsax",
				orgAllowlist: map[string]bool{"acme": true},
			},
		},
		notifiers: []notifierInstance{{name: "slack", notifier: notifier}},
	}
	return env
}

func TestHandle_MultiProvider_GitHubDeliveryRoutesCorrectly(t *testing.T) {
	ghPR := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	env := newMultiProviderTestEnv(t, ghPR, http.NewServeMux()) // forgejo mux unused by this test

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "nice", "html_url": "https://github.com/acme/widgets/pull/42#issuecomment-1"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", sign(testSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification via the GitHub instance, got %d: %v", len(env.sent), env.sent)
	}
	if !strings.Contains(env.sent[0], "github.com/acme/widgets/pull/42") {
		t.Errorf("expected the GitHub PR's own URL in the notification, got %q", env.sent[0])
	}
}

func TestHandle_MultiProvider_ForgejoDeliveryRoutesCorrectly(t *testing.T) {
	ghPR := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	forgejoMux := http.NewServeMux() // IsSubscribed short-circuits on author match; no routes needed
	env := newMultiProviderTestEnv(t, ghPR, forgejoMux)

	body := []byte(`{
		"action": "created",
		"issue": {"number": 42},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
		"comment": {"user": {"login": "reviewer1"}, "body": "nice", "html_url": "https://forgejo.example.com/acme/widgets/pulls/42#issuecomment-1"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"sender": {"login": "reviewer1"},
		"is_pull": true
	}`)

	if err := env.handler.Handle(context.Background(), "issue_comment", signHex(testForgejoSecret, body), body); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(env.sent) != 1 {
		t.Fatalf("expected 1 notification via the Forgejo instance, got %d: %v", len(env.sent), env.sent)
	}
	if !strings.Contains(env.sent[0], "forgejo.example.com/acme/widgets/pulls/42") {
		t.Errorf("expected the Forgejo PR's own URL in the notification, got %q", env.sent[0])
	}
}

func TestHandle_MultiProvider_SignatureMatchingNoInstanceStillRejects(t *testing.T) {
	ghPR := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newMultiProviderTestEnv(t, ghPR, http.NewServeMux())

	body := []byte(`{"action":"created"}`)
	// Neither the GitHub-shaped nor Forgejo-shaped signature format.
	if err := env.handler.Handle(context.Background(), "issue_comment", "garbage", body); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
	if len(env.sent) != 0 {
		t.Errorf("expected no notification, got %v", env.sent)
	}
}

// TestWebhookMeta_PicksVerifyingProviderNotFirstHeaderMatch reproduces a
// real-world bug found testing against a live Forgejo instance: Forgejo
// webhook deliveries also carry X-GitHub-Event/X-Hub-Signature-256 (and
// X-Gitea-*/X-Gogs-*) headers alongside its own X-Forgejo-* ones, for
// drop-in compatibility with tools expecting those formats. With a GitHub
// provider instance configured first, WebhookMeta used to return whichever
// instance's header *names* matched first, regardless of whether that
// instance's secret actually verified -- handing Handle a GitHub-formatted
// signature string for what was really a Forgejo delivery, which could
// never verify against either secret (wrong secret for GitHub's own secret;
// an unparseable "sha256="-prefixed string for Forgejo's hex-only
// verifier). This asserts WebhookMeta now tries each instance's own
// (extract, verify) pair together, so it picks Forgejo's correct header
// format even though GitHub's happens to also be present and is checked
// first.
func TestWebhookMeta_PicksVerifyingProviderNotFirstHeaderMatch(t *testing.T) {
	ghPR := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}}
	env := newMultiProviderTestEnv(t, ghPR, http.NewServeMux())

	body := []byte(`{"action":"created"}`)
	forgejoSig := signHex(testForgejoSecret, body)

	// Mirrors a real cross-vendor Forgejo delivery: GitHub-shaped headers
	// present but carrying a signature that was never computed with the
	// GitHub instance's actual secret (a real delivery's "same" signature
	// value is only ever valid in the one signing scheme it was computed
	// for -- this is not a value that could ever verify as GitHub's own).
	headers := map[string]string{
		"x-github-event":      "issue_comment",
		"x-hub-signature-256": "sha256=0000000000000000000000000000000000000000000000000000000000000000",
		"x-forgejo-event":     "issue_comment",
		"x-forgejo-signature": forgejoSig,
	}

	eventType, signature := env.handler.WebhookMeta(headers, body)
	if eventType != "issue_comment" || signature != forgejoSig {
		t.Fatalf("WebhookMeta() = (%q, %q), want (%q, %q) -- picked GitHub's header format instead of Forgejo's verifying one", eventType, signature, "issue_comment", forgejoSig)
	}
}

// --- Multi-instance notifiers: fan-out to 2 Slack destinations, each with
// its own independent thread ---

// newMultiNotifierBotTokenTestEnv wires a Handler with one GitHub provider
// and two bot-token Slack notifier instances, each backed by its own fake
// Slack server and sharing one in-memory thread store (as production does)
// — proving thread state stays independent per notifier via key namespacing.
func newMultiNotifierBotTokenTestEnv(t *testing.T, pr provider.PullRequest) (h *Handler, sentA, sentB *[]sentMessage, updatesA, updatesB *[]sentUpdate) {
	t.Helper()

	ghMux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, pr) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Commit{}) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/reviews", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Review{}) })
	ghMux.HandleFunc("/repos/acme/widgets/issues/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Comment{}) })
	ghMux.HandleFunc("/repos/acme/widgets/pulls/42/comments", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []provider.Comment{}) })
	ghServer := httptest.NewServer(ghMux)
	t.Cleanup(ghServer.Close)

	newFakeSlackServer := func(sent *[]sentMessage, updates *[]sentUpdate) *httptest.Server {
		var tsCounter int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Text     string `json:"text"`
				ThreadTS string `json:"thread_ts"`
				TS       string `json:"ts"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)

			if body.TS != "" {
				*updates = append(*updates, sentUpdate{ts: body.TS, text: body.Text})
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				return
			}

			*sent = append(*sent, sentMessage{text: body.Text, threadTS: body.ThreadTS})
			ts := body.ThreadTS
			if ts == "" {
				tsCounter++
				ts = fmt.Sprintf("2000.%04d", tsCounter)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": ts})
		}))
		return server
	}

	var sA, sB []sentMessage
	var uA, uB []sentUpdate
	serverA := newFakeSlackServer(&sA, &uA)
	t.Cleanup(serverA.Close)
	serverB := newFakeSlackServer(&sB, &uB)
	t.Cleanup(serverB.Close)

	notifierA, err := slack.NewForTesting(slack.Config{Method: slack.MethodBotToken, BotToken: "xoxb-a", Target: "C-A"}, serverA.URL, serverA.URL)
	if err != nil {
		t.Fatalf("slack.NewForTesting() error = %v", err)
	}
	notifierB, err := slack.NewForTesting(slack.Config{Method: slack.MethodBotToken, BotToken: "xoxb-b", Target: "C-B"}, serverB.URL, serverB.URL)
	if err != nil {
		t.Fatalf("slack.NewForTesting() error = %v", err)
	}

	handler := &Handler{
		providers: []providerInstance{{
			name:         "github",
			provider:     &fakeGitHubProvider{clientBaseURL: ghServer.URL},
			username:     "emmahsax",
			orgAllowlist: map[string]bool{"acme": true},
		}},
		notifiers: []notifierInstance{
			{name: "notifier-a", notifier: notifierA, supportsThreading: true},
			{name: "notifier-b", notifier: notifierB, supportsThreading: true},
		},
		threadStore: newFakeThreadStore(),
	}
	return handler, &sA, &sB, &uA, &uB
}

func TestHandle_MultiNotifier_FansOutWithIndependentThreads(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sentA, sentB, _, _ := newMultiNotifierBotTokenTestEnv(t, pr)

	comment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, comment), comment); err != nil {
		t.Fatalf("Handle() first comment error = %v", err)
	}

	if len(*sentA) != 2 {
		t.Fatalf("notifier A: expected header + reply, got %d: %+v", len(*sentA), *sentA)
	}
	if len(*sentB) != 2 {
		t.Fatalf("notifier B: expected header + reply, got %d: %+v", len(*sentB), *sentB)
	}
	if (*sentA)[0].threadTS != "" || (*sentB)[0].threadTS != "" {
		t.Error("expected both notifiers' header messages to have no thread_ts")
	}

	// A second event should reply into each notifier's own existing
	// thread (not create a new header, not cross-reference the other
	// notifier's thread ts).
	secondComment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer2"}, "body": "second"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer2"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, secondComment), secondComment); err != nil {
		t.Fatalf("Handle() second comment error = %v", err)
	}

	if len(*sentA) != 3 || len(*sentB) != 3 {
		t.Fatalf("expected exactly 1 new reply per notifier, got A=%d B=%d", len(*sentA), len(*sentB))
	}
	// index 0 is each notifier's own header (threadTS ""); index 1/2 are
	// its two replies, which must thread against that same header's ts.
	if (*sentA)[1].threadTS == "" || (*sentA)[2].threadTS != (*sentA)[1].threadTS {
		t.Errorf("expected notifier A's second reply to thread against its first reply's ts, got %q vs %q", (*sentA)[2].threadTS, (*sentA)[1].threadTS)
	}
	if (*sentB)[1].threadTS == "" || (*sentB)[2].threadTS != (*sentB)[1].threadTS {
		t.Errorf("expected notifier B's second reply to thread against its first reply's ts, got %q vs %q", (*sentB)[2].threadTS, (*sentB)[1].threadTS)
	}
}

func TestHandle_MultiNotifier_TitleEditRefreshesBothHeaders(t *testing.T) {
	pr := provider.PullRequest{Number: 42, Draft: false, Author: provider.User{Login: "emmahsax"}, HTMLURL: "https://github.com/acme/widgets/pull/42", Title: "Add widget support"}
	h, sentA, sentB, updatesA, updatesB := newMultiNotifierBotTokenTestEnv(t, pr)

	comment := []byte(`{
		"action": "created",
		"issue": {"number": 42, "pull_request": {}},
		"comment": {"user": {"login": "reviewer1"}, "body": "first"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "reviewer1"}
	}`)
	if err := h.Handle(context.Background(), "issue_comment", sign(testSecret, comment), comment); err != nil {
		t.Fatalf("Handle() comment error = %v", err)
	}

	edited := []byte(`{
		"action": "edited",
		"changes": {"title": {"from": "Add widget support"}},
		"pull_request": {"number": 42, "draft": false, "title": "Add much better widget support", "user": {"login": "emmahsax"}, "html_url": "https://github.com/acme/widgets/pull/42"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"installation": {"id": 1},
		"sender": {"login": "emmahsax"}
	}`)
	if err := h.Handle(context.Background(), "pull_request", sign(testSecret, edited), edited); err != nil {
		t.Fatalf("Handle() edited error = %v", err)
	}

	if len(*updatesA) != 1 || len(*updatesB) != 1 {
		t.Fatalf("expected 1 chat.update per notifier, got A=%d B=%d", len(*updatesA), len(*updatesB))
	}
	want := "*<https://github.com/acme/widgets/pull/42|acme/widgets#42> (@emmahsax):* Add much better widget support"
	if (*updatesA)[0].text != want || (*updatesB)[0].text != want {
		t.Errorf("update text A=%q B=%q, want %q", (*updatesA)[0].text, (*updatesB)[0].text, want)
	}
	// sentA/sentB[0] is each notifier's header post (its own request
	// carries no thread_ts); sentA/sentB[1] is the reply that threaded
	// against it, whose thread_ts is that header's real ts — the value
	// the chat.update call should target.
	if (*updatesA)[0].ts != (*sentA)[1].threadTS {
		t.Errorf("notifier A's update ts = %q, want its own header ts %q", (*updatesA)[0].ts, (*sentA)[1].threadTS)
	}
	if (*updatesB)[0].ts != (*sentB)[1].threadTS {
		t.Errorf("notifier B's update ts = %q, want its own header ts %q", (*updatesB)[0].ts, (*sentB)[1].threadTS)
	}
}
