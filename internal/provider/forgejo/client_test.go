package forgejo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newTestClient(t *testing.T, mux *http.ServeMux) *Client {
	t.Helper()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	c, err := NewClient(context.Background(), server.URL, "test-token")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	return c
}

func TestClient_PullRequest(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/acme/widgets/pulls/42", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"number":   42,
			"draft":    false,
			"merged":   true,
			"user":     map[string]any{"login": "emmahsax"},
			"html_url": "https://forgejo.example.com/acme/widgets/pulls/42",
			"title":    "Add widget support",
		})
	})
	c := newTestClient(t, mux)

	pr, err := c.PullRequest(context.Background(), "acme", "widgets", 42)
	if err != nil {
		t.Fatalf("PullRequest() error = %v", err)
	}
	if pr.Number != 42 || pr.Draft || !pr.Merged || pr.Author.Login != "emmahsax" || pr.Title != "Add widget support" {
		t.Errorf("PullRequest() = %+v", pr)
	}
}

func TestClient_PullRequestCommits_Paginates(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/acme/widgets/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "1":
			w.Header().Set("Link", `<http://example/api/v1/repos/acme/widgets/pulls/42/commits?page=2>; rel="next"`)
			writeJSON(w, []map[string]any{{"author": map[string]any{"login": "alice"}}})
		case "2":
			writeJSON(w, []map[string]any{{"author": map[string]any{"login": "bob"}}})
		default:
			t.Errorf("unexpected page %q", r.URL.Query().Get("page"))
		}
	})
	c := newTestClient(t, mux)

	commits, err := c.PullRequestCommits(context.Background(), "acme", "widgets", 42)
	if err != nil {
		t.Fatalf("PullRequestCommits() error = %v", err)
	}
	if len(commits) != 2 {
		t.Fatalf("expected 2 commits across pages, got %d: %+v", len(commits), commits)
	}
	if commits[0].Author.Login != "alice" || commits[1].Author.Login != "bob" {
		t.Errorf("commits = %+v", commits)
	}
}

func TestClient_PullRequestCommits_NoLinkedAccount(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/acme/widgets/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{{"author": nil}})
	})
	c := newTestClient(t, mux)

	commits, err := c.PullRequestCommits(context.Background(), "acme", "widgets", 42)
	if err != nil {
		t.Fatalf("PullRequestCommits() error = %v", err)
	}
	if len(commits) != 1 || commits[0].Author != nil {
		t.Errorf("expected one commit with nil Author, got %+v", commits)
	}
}

func TestClient_PullRequestReviews(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/acme/widgets/pulls/42/reviews", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{"id": 1, "user": map[string]any{"login": "reviewer1"}, "state": "APPROVED", "body": "LGTM", "html_url": "https://x/review/1"},
		})
	})
	c := newTestClient(t, mux)

	reviews, err := c.PullRequestReviews(context.Background(), "acme", "widgets", 42)
	if err != nil {
		t.Fatalf("PullRequestReviews() error = %v", err)
	}
	if len(reviews) != 1 || reviews[0].User.Login != "reviewer1" || reviews[0].Body != "LGTM" {
		t.Errorf("reviews = %+v", reviews)
	}
}

func TestClient_IssueComments(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/acme/widgets/issues/42/comments", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{"user": map[string]any{"login": "reviewer1"}},
		})
	})
	c := newTestClient(t, mux)

	comments, err := c.IssueComments(context.Background(), "acme", "widgets", 42)
	if err != nil {
		t.Fatalf("IssueComments() error = %v", err)
	}
	if len(comments) != 1 || comments[0].User.Login != "reviewer1" {
		t.Errorf("comments = %+v", comments)
	}
}

// ReviewComments has no flat endpoint in Forgejo's API: it lists every
// review, then fetches and flattens each review's own comments.
func TestClient_ReviewComments_FlattensAcrossReviews(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/acme/widgets/pulls/42/reviews", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{"id": 1, "user": map[string]any{"login": "reviewer1"}, "state": "APPROVED"},
			{"id": 2, "user": map[string]any{"login": "reviewer2"}, "state": "COMMENT"},
		})
	})
	mux.HandleFunc("/api/v1/repos/acme/widgets/pulls/42/reviews/1/comments", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{{"user": map[string]any{"login": "reviewer1"}}})
	})
	mux.HandleFunc("/api/v1/repos/acme/widgets/pulls/42/reviews/2/comments", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{"user": map[string]any{"login": "reviewer2"}},
			{"user": map[string]any{"login": "someone-else"}},
		})
	})
	c := newTestClient(t, mux)

	comments, err := c.ReviewComments(context.Background(), "acme", "widgets", 42)
	if err != nil {
		t.Fatalf("ReviewComments() error = %v", err)
	}
	if len(comments) != 3 {
		t.Fatalf("expected 3 flattened comments across 2 reviews, got %d: %+v", len(comments), comments)
	}
}
