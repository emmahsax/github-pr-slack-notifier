package provider

// Kind identifies the semantic category of a normalized webhook Event —
// not necessarily the literal event-type string a given provider's
// webhook delivery uses (though today's four values happen to match
// GitHub's own event-type names 1:1).
type Kind string

const (
	KindIssueComment             Kind = "issue_comment"
	KindPullRequestReview        Kind = "pull_request_review"
	KindPullRequestReviewComment Kind = "pull_request_review_comment"
	KindPullRequest              Kind = "pull_request"
)

// Event is the provider-agnostic normalization of one webhook delivery.
type Event struct {
	Kind Kind

	RepoOwner, RepoName, RepoHTMLURL string
	// AuthRef is opaque and provider-defined (e.g. a GitHub App
	// installation ID) — callers only ever pass it to Provider.Client,
	// never interpret it themselves.
	AuthRef     string
	SenderLogin string
	// Action is the provider's raw action/verb, e.g. "created",
	// "submitted", "closed", "reopened", "labeled", "unlabeled",
	// "synchronize", "edited".
	Action string

	// PR is non-nil when the provider's payload includes the full PR
	// object inline. Nil when the payload only references the PR by
	// number (GitHub's issue_comment, which represents PRs as issues) —
	// callers must then fetch it via Client.PullRequest using PRNumber.
	PR       *PullRequest
	PRNumber int

	// IsPullRequestComment distinguishes a comment on a PR from a comment
	// on a plain issue. Only meaningful/variable for KindIssueComment;
	// always true for KindPullRequestReviewComment.
	IsPullRequestComment bool

	CommentBody, CommentHTMLURL string

	// ReviewState is one of "approved", "changes_requested", "commented",
	// "dismissed", or "pending" (KindPullRequestReview only).
	ReviewState   string
	ReviewBody    string
	ReviewHTMLURL string

	LabelName     string // KindPullRequest, Action in {"labeled","unlabeled"}
	TitleChanged  bool   // KindPullRequest, Action == "edited"
	HeadCommitSHA string // KindPullRequest, Action == "synchronize"
}

// User is the subset of a provider's user/account object this notifier needs.
type User struct {
	Login string `json:"login"`
}

// PullRequest is the subset of a provider's pull request object this
// notifier needs to evaluate subscription and notification rules.
type PullRequest struct {
	Number  int    `json:"number"`
	Draft   bool   `json:"draft"`
	Merged  bool   `json:"merged"`
	Author  User   `json:"user"`
	HTMLURL string `json:"html_url"`
	Title   string `json:"title"`
}

// Commit is the subset of a PR commit object needed to check authorship.
// Author is the provider's linked account for the commit, and is nil when
// the commit's email address isn't associated with any account.
type Commit struct {
	Author *User `json:"author"`
}

// Review is the subset of a PR review needed to check subscription and
// notification state.
type Review struct {
	User    User   `json:"user"`
	State   string `json:"state"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
}

// Comment is the subset of an issue comment or PR review comment needed
// to check authorship.
type Comment struct {
	User User `json:"user"`
}
