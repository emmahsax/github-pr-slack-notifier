package github

// Config holds the GitHub App credentials needed to authenticate webhook
// deliveries and exchange installation access tokens.
type Config struct {
	// WebhookSecret verifies inbound webhook signatures (SEC-002).
	WebhookSecret string
	// AppID is the GitHub App's numeric ID, used as the JWT issuer.
	AppID string
	// AppPrivateKey is the App's PEM-encoded RSA private key.
	AppPrivateKey []byte
}
