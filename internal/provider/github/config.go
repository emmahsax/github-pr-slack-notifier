package github

// Config holds the GitHub App credentials needed to authenticate webhook
// deliveries and exchange installation access tokens, plus the scope of
// whose activity this deployment watches.
type Config struct {
	// WebhookSecret verifies inbound webhook signatures (SEC-002).
	WebhookSecret string
	// AppID is the GitHub App's numeric ID, used as the JWT issuer.
	AppID string
	// AppPrivateKey is the App's PEM-encoded RSA private key.
	AppPrivateKey []byte
	// Username is the GitHub login whose subscriptions are evaluated (REQ-001).
	Username string
	// OrgAllowlist is the set of GitHub organizations this deployment watches (REQ-009).
	OrgAllowlist map[string]bool
	// BaseURL overrides the REST API base, e.g. a GitHub Enterprise Server
	// instance's "https://github.example.com/api/v3". Empty means
	// api.github.com. Webhook payload shapes, signature format, and event
	// vocabulary are identical to github.com — only the REST API base
	// differs for a self-hosted/Enterprise instance.
	//
	// UNTESTED against a real GitHub Enterprise Server instance — written
	// from GitHub's documented API base path convention, not verified
	// against a live GHES deployment. Confirm the exact path format (and
	// whether anything else actually differs) before relying on this.
	BaseURL string
}
