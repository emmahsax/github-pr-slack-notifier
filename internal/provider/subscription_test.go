package provider_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/emmahsax/github-pr-slack-notifier/internal/provider"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider/github"
)

// newTestClient serves fixed JSON bodies for the four subscription-check
// endpoints, keyed by the last path segment before any query string.
func newTestClient(t *testing.T, commits []provider.Commit, reviews []provider.Review, issueComments, reviewComments []provider.Comment) provider.Client {
	t.Helper()

	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/repos/acme/widgets/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) { write(w, commits) })
	mux.HandleFunc("/repos/acme/widgets/pulls/42/reviews", func(w http.ResponseWriter, r *http.Request) { write(w, reviews) })
	mux.HandleFunc("/repos/acme/widgets/issues/42/comments", func(w http.ResponseWriter, r *http.Request) { write(w, issueComments) })
	mux.HandleFunc("/repos/acme/widgets/pulls/42/comments", func(w http.ResponseWriter, r *http.Request) { write(w, reviewComments) })

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return github.NewInstallationClient("test-token", github.WithBaseURL(server.URL))
}

func TestIsSubscribed_Author(t *testing.T) {
	client := newTestClient(t, nil, nil, nil, nil)
	pr := &provider.PullRequest{Number: 42, Author: provider.User{Login: "emmahsax"}}

	subscribed, err := provider.IsSubscribed(context.Background(), client, "acme", "widgets", pr, "emmahsax")
	if err != nil {
		t.Fatalf("IsSubscribed() error = %v", err)
	}
	if !subscribed {
		t.Error("expected PR author to be subscribed")
	}
}

func TestIsSubscribed_Committer(t *testing.T) {
	client := newTestClient(t, []provider.Commit{{Author: &provider.User{Login: "emmahsax"}}}, nil, nil, nil)
	pr := &provider.PullRequest{Number: 42, Author: provider.User{Login: "someone-else"}}

	subscribed, err := provider.IsSubscribed(context.Background(), client, "acme", "widgets", pr, "emmahsax")
	if err != nil {
		t.Fatalf("IsSubscribed() error = %v", err)
	}
	if !subscribed {
		t.Error("expected committer to be subscribed even though they didn't author the PR")
	}
}

func TestIsSubscribed_Reviewer(t *testing.T) {
	client := newTestClient(t, nil, []provider.Review{{User: provider.User{Login: "emmahsax"}, State: "approved"}}, nil, nil)
	pr := &provider.PullRequest{Number: 42, Author: provider.User{Login: "someone-else"}}

	subscribed, err := provider.IsSubscribed(context.Background(), client, "acme", "widgets", pr, "emmahsax")
	if err != nil {
		t.Fatalf("IsSubscribed() error = %v", err)
	}
	if !subscribed {
		t.Error("expected reviewer to be subscribed")
	}
}

func TestIsSubscribed_Commenter(t *testing.T) {
	client := newTestClient(t, nil, nil, []provider.Comment{{User: provider.User{Login: "emmahsax"}}}, nil)
	pr := &provider.PullRequest{Number: 42, Author: provider.User{Login: "someone-else"}}

	subscribed, err := provider.IsSubscribed(context.Background(), client, "acme", "widgets", pr, "emmahsax")
	if err != nil {
		t.Fatalf("IsSubscribed() error = %v", err)
	}
	if !subscribed {
		t.Error("expected issue commenter to be subscribed")
	}
}

func TestIsSubscribed_ReviewCommenter(t *testing.T) {
	client := newTestClient(t, nil, nil, nil, []provider.Comment{{User: provider.User{Login: "emmahsax"}}})
	pr := &provider.PullRequest{Number: 42, Author: provider.User{Login: "someone-else"}}

	subscribed, err := provider.IsSubscribed(context.Background(), client, "acme", "widgets", pr, "emmahsax")
	if err != nil {
		t.Fatalf("IsSubscribed() error = %v", err)
	}
	if !subscribed {
		t.Error("expected review commenter to be subscribed")
	}
}

// TestIsSubscribed_ReviewRequestedOnly verifies REQ-002: a user who has
// never authored, committed to, reviewed, or commented on a PR is NOT
// subscribed, even though in real usage they may have been requested as a
// reviewer or @mentioned — this function has no way to see those signals
// at all, by design.
func TestIsSubscribed_ReviewRequestedOnly(t *testing.T) {
	client := newTestClient(t, nil, nil, nil, nil)
	pr := &provider.PullRequest{Number: 42, Author: provider.User{Login: "someone-else"}}

	subscribed, err := provider.IsSubscribed(context.Background(), client, "acme", "widgets", pr, "emmahsax")
	if err != nil {
		t.Fatalf("IsSubscribed() error = %v", err)
	}
	if subscribed {
		t.Error("expected no subscription when the user has taken no explicit action on the PR")
	}
}

func TestIsSubscribed_CommitWithNoLinkedAccount(t *testing.T) {
	client := newTestClient(t, []provider.Commit{{Author: nil}}, nil, nil, nil)
	pr := &provider.PullRequest{Number: 42, Author: provider.User{Login: "someone-else"}}

	subscribed, err := provider.IsSubscribed(context.Background(), client, "acme", "widgets", pr, "emmahsax")
	if err != nil {
		t.Fatalf("IsSubscribed() error = %v", err)
	}
	if subscribed {
		t.Error("expected no subscription when a commit has no linked GitHub account")
	}
}
