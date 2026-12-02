package forgejo

// Config holds the credentials and scope needed to authenticate webhook
// deliveries and REST API calls against a self-hosted Forgejo instance.
type Config struct {
	// BaseURL is the instance's API base, e.g. "https://forgejo.example.com".
	BaseURL string
	// Token is a personal access token, sent as "Authorization: token <Token>".
	Token string
	// WebhookSecret verifies inbound webhook signatures (X-Forgejo-Signature).
	WebhookSecret string
	// Username is the Forgejo login whose subscriptions are evaluated (REQ-001).
	Username string
	// OrgAllowlist is the set of Forgejo organizations this deployment watches (REQ-009).
	OrgAllowlist map[string]bool
}
