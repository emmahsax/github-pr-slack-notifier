package forgejo

import sdk "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v4"

// The structs below are Forgejo's inbound webhook JSON shapes (as sent by
// the server, confirmed against modules/structs/hook.go in
// codeberg.org/forgejo/forgejo), reusing forgejo-sdk's own REST types
// (sdk.PullRequest, sdk.Issue, sdk.Comment, sdk.Repository, sdk.User,
// sdk.Label) for their shared sub-objects rather than redefining them —
// the SDK's json tags already match the webhook payloads for these
// fields.

// ChangesFromPayload is the "previous value" half of a field-level diff in
// a webhook delivery's Changes.
type ChangesFromPayload struct {
	From string `json:"from"`
}

// ChangesPayload is present on a "pull_request"/"issue_comment" event with
// action "edited", with exactly the sub-field(s) that actually changed
// populated — Forgejo omits keys for anything that didn't change, same as
// GitHub.
type ChangesPayload struct {
	Title *ChangesFromPayload `json:"title,omitempty"`
	Body  *ChangesFromPayload `json:"body,omitempty"`
	Ref   *ChangesFromPayload `json:"ref,omitempty"`
}

// ReviewPayload carries a review verdict's own content. It has no
// reviewer/user field or HTML URL of its own — the top-level Sender on
// IssueCommentPayload/PullRequestPayload is who performed it.
type ReviewPayload struct {
	Type    string `json:"type"`
	Content string `json:"content"`
}

// IssueCommentPayload is the payload for the "issue_comment" webhook event
// — Forgejo's single wire event for plain issue comments, general PR
// comments, and inline diff comments alike (unlike GitHub, which splits
// inline diff comments into a separate "pull_request_review_comment"
// event). PullRequest is non-nil exactly when IsPull is true, and already
// carries the full PR object — no follow-up fetch needed, unlike GitHub's
// issue_comment.
type IssueCommentPayload struct {
	Action      string           `json:"action"`
	Issue       *sdk.Issue       `json:"issue"`
	PullRequest *sdk.PullRequest `json:"pull_request,omitempty"`
	Comment     *sdk.Comment     `json:"comment"`
	Changes     *ChangesPayload  `json:"changes,omitempty"`
	Repository  *sdk.Repository  `json:"repository"`
	Sender      *sdk.User        `json:"sender"`
	IsPull      bool             `json:"is_pull"`
}

// PullRequestPayload is the payload for the "pull_request" event (PR
// lifecycle actions: opened/closed/reopened/edited/labeled/synchronized/
// etc.) and for the three review-verdict events this notifier also
// handles — pull_request_approved/pull_request_rejected/
// pull_request_comment — which are delivered with Action always
// "reviewed" and the verdict itself carried in Review.Type/Review.Content
// (see ReviewPayload), not a separate review.state-style field like
// GitHub's.
type PullRequestPayload struct {
	Action      string           `json:"action"`
	Index       int64            `json:"number"`
	Changes     *ChangesPayload  `json:"changes,omitempty"`
	PullRequest *sdk.PullRequest `json:"pull_request"`
	Repository  *sdk.Repository  `json:"repository"`
	Sender      *sdk.User        `json:"sender"`
	Review      *ReviewPayload   `json:"review"`
	// Label exists on the wire struct but is never actually populated by
	// Forgejo's server for label_updated/label_cleared deliveries (verified
	// against services/webhook/notifier.go) — present here only for
	// documentation; do not rely on it.
	Label *sdk.Label `json:"label,omitempty"`
}
