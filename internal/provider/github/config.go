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
}
