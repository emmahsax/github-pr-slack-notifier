package forgejo

import (
	"errors"
	"testing"

	"github.com/emmahsax/github-pr-slack-notifier/internal/provider"
)

func TestWebhookMeta(t *testing.T) {
	headers := map[string]string{
		"x-forgejo-event":     "issue_comment",
		"x-forgejo-signature": "deadbeef",
		"x-forgejo-delivery":  "ignored",
	}
	eventType, signature := WebhookMeta(headers)
	if eventType != "issue_comment" || signature != "deadbeef" {
		t.Errorf("WebhookMeta() = (%q, %q)", eventType, signature)
	}
}

func TestParseEvent_UnhandledEventType(t *testing.T) {
	_, err := ParseEvent("ping", []byte(`{}`))
	if !errors.Is(err, provider.ErrUnhandledEvent) {
		t.Fatalf("ParseEvent() error = %v, want ErrUnhandledEvent", err)
	}
}

func TestParseEvent_IssueComment_PlainIssue(t *testing.T) {
	body := []byte(`{
		"action": "created",
		"issue": {"number": 7},
		"comment": {"body": "hi", "html_url": "https://forgejo.example.com/acme/widgets/issues/7#issuecomment-1", "user": {"login": "someone"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://forgejo.example.com/acme/widgets"},
		"sender": {"login": "someone"},
		"is_pull": false
	}`)

	evt, err := ParseEvent("issue_comment", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if evt.Kind != provider.KindIssueComment {
		t.Errorf("Kind = %v", evt.Kind)
	}
	if evt.IsPullRequestComment {
		t.Error("expected IsPullRequestComment = false for a plain issue comment")
	}
	if evt.PR != nil {
		t.Errorf("expected nil PR for a plain issue comment, got %+v", evt.PR)
	}
	if evt.PRNumber != 7 {
		t.Errorf("PRNumber = %d, want 7", evt.PRNumber)
	}
	if evt.RepoOwner != "acme" || evt.RepoName != "widgets" {
		t.Errorf("RepoOwner/RepoName = %q/%q", evt.RepoOwner, evt.RepoName)
	}
}

func TestParseEvent_IssueComment_OnPullRequest(t *testing.T) {
	body := []byte(`{
		"action": "created",
		"issue": {"number": 42},
		"pull_request": {"number": 42, "draft": false, "merged": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
		"comment": {"body": "nice", "html_url": "https://forgejo.example.com/acme/widgets/pulls/42#issuecomment-5", "user": {"login": "reviewer1"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://forgejo.example.com/acme/widgets"},
		"sender": {"login": "reviewer1"},
		"is_pull": true
	}`)

	evt, err := ParseEvent("issue_comment", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if !evt.IsPullRequestComment {
		t.Error("expected IsPullRequestComment = true")
	}
	if evt.PR == nil {
		t.Fatal("expected a non-nil embedded PR — Forgejo's issue_comment payload always includes it when is_pull is true")
	}
	if evt.PR.Number != 42 || evt.PR.Title != "Add widget support" || evt.PR.Author.Login != "emmahsax" {
		t.Errorf("PR = %+v", evt.PR)
	}
	if evt.CommentBody != "nice" || evt.CommentHTMLURL != "https://forgejo.example.com/acme/widgets/pulls/42#issuecomment-5" {
		t.Errorf("CommentBody/CommentHTMLURL = %q/%q", evt.CommentBody, evt.CommentHTMLURL)
	}
	if evt.SenderLogin != "reviewer1" {
		t.Errorf("SenderLogin = %q", evt.SenderLogin)
	}
}

func TestParseEvent_ReviewVerdicts(t *testing.T) {
	tests := []struct {
		eventType string
		wantState string
	}{
		{"pull_request_approved", "approved"},
		{"pull_request_rejected", "changes_requested"},
		{"pull_request_comment", "commented"},
	}

	for _, tt := range tests {
		t.Run(tt.eventType, func(t *testing.T) {
			body := []byte(`{
				"action": "reviewed",
				"number": 42,
				"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
				"repository": {"name": "widgets", "owner": {"login": "acme"}},
				"sender": {"login": "reviewer1"},
				"review": {"type": "` + tt.eventType + `", "content": "Looks good"}
			}`)

			evt, err := ParseEvent(tt.eventType, body)
			if err != nil {
				t.Fatalf("ParseEvent() error = %v", err)
			}
			if evt.Kind != provider.KindPullRequestReview {
				t.Errorf("Kind = %v", evt.Kind)
			}
			if evt.Action != "submitted" {
				t.Errorf("Action = %q, want %q (handler.handlePullRequestReview requires this)", evt.Action, "submitted")
			}
			if evt.ReviewState != tt.wantState {
				t.Errorf("ReviewState = %q, want %q", evt.ReviewState, tt.wantState)
			}
			if evt.ReviewBody != "Looks good" {
				t.Errorf("ReviewBody = %q", evt.ReviewBody)
			}
			if evt.ReviewHTMLURL != "" {
				t.Errorf("ReviewHTMLURL = %q, want empty (Forgejo doesn't provide one)", evt.ReviewHTMLURL)
			}
			if evt.SenderLogin != "reviewer1" {
				t.Errorf("SenderLogin = %q", evt.SenderLogin)
			}
		})
	}
}

func TestParseEvent_PullRequest_Closed(t *testing.T) {
	body := []byte(`{
		"action": "closed",
		"number": 42,
		"pull_request": {"number": 42, "draft": false, "merged": true, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"sender": {"login": "reviewer1"}
	}`)

	evt, err := ParseEvent("pull_request", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if evt.Action != "closed" || !evt.PR.Merged {
		t.Errorf("Action = %q, PR.Merged = %v", evt.Action, evt.PR.Merged)
	}
}

func TestParseEvent_PullRequest_Edited_TitleChanged(t *testing.T) {
	body := []byte(`{
		"action": "edited",
		"number": 42,
		"changes": {"title": {"from": "Old title"}},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "New title"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"sender": {"login": "emmahsax"}
	}`)

	evt, err := ParseEvent("pull_request", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if !evt.TitleChanged {
		t.Error("expected TitleChanged = true when changes.title is present")
	}
}

func TestParseEvent_PullRequest_Edited_NonTitleChange(t *testing.T) {
	body := []byte(`{
		"action": "edited",
		"number": 42,
		"changes": {"body": {"from": "old body"}},
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"sender": {"login": "emmahsax"}
	}`)

	evt, err := ParseEvent("pull_request", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if evt.TitleChanged {
		t.Error("expected TitleChanged = false when only changes.body is present")
	}
}

func TestParseEvent_PullRequest_Synchronized_TranslatesActionNoCommitSHA(t *testing.T) {
	body := []byte(`{
		"action": "synchronized",
		"number": 42,
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}, "html_url": "https://forgejo.example.com/acme/widgets/pulls/42", "title": "Add widget support"},
		"repository": {"name": "widgets", "owner": {"login": "acme"}, "html_url": "https://forgejo.example.com/acme/widgets"},
		"sender": {"login": "reviewer1"}
	}`)

	evt, err := ParseEvent("pull_request", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if evt.Action != "synchronize" {
		t.Errorf("Action = %q, want %q (translated from Forgejo's \"synchronized\")", evt.Action, "synchronize")
	}
	if evt.HeadCommitSHA != "" {
		t.Errorf("HeadCommitSHA = %q, want empty — Forgejo's synchronized payload carries no commit SHA", evt.HeadCommitSHA)
	}
}

func TestParseEvent_PullRequest_LabelUpdated_NoLabelName(t *testing.T) {
	body := []byte(`{
		"action": "label_updated",
		"number": 42,
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"sender": {"login": "reviewer1"}
	}`)

	evt, err := ParseEvent("pull_request", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if evt.Action != "label_updated" {
		t.Errorf("Action = %q, want %q (passed through literally)", evt.Action, "label_updated")
	}
	if evt.LabelName != "" {
		t.Errorf("LabelName = %q, want empty — Forgejo never populates this", evt.LabelName)
	}
}

func TestParseEvent_PullRequest_UnmatchedActionPassesThrough(t *testing.T) {
	body := []byte(`{
		"action": "milestoned",
		"number": 42,
		"pull_request": {"number": 42, "draft": false, "user": {"login": "emmahsax"}},
		"repository": {"name": "widgets", "owner": {"login": "acme"}},
		"sender": {"login": "reviewer1"}
	}`)

	evt, err := ParseEvent("pull_request", body)
	if err != nil {
		t.Fatalf("ParseEvent() error = %v", err)
	}
	if evt.Action != "milestoned" {
		t.Errorf("Action = %q, want %q — handler.go's default case no-ops unrecognized actions", evt.Action, "milestoned")
	}
}
