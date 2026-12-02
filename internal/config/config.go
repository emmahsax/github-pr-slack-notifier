// Package config loads runtime configuration from environment variables.
// Non-secret values (org allowlist, username, delivery method) come in as
// plain env vars; secret values (GitHub App private key, webhook secret,
// Slack credential) are expected to already be resolved into env vars by
// the deployment layer (e.g. Terraform reading SSM SecureString params) —
// this package does not talk to SSM itself.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/emmahsax/github-pr-slack-notifier/internal/notifier/slack"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider/forgejo"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider/github"
)

type Config struct {
	// ProviderType selects which git-hosting platform delivers webhooks.
	// Empty is equivalent to "github", the only implementation today.
	ProviderType string
	// GitHub is the GitHub App configuration (SEC-002), used when
	// ProviderType is "github" (or empty). Username/OrgAllowlist here are
	// per-provider, not shared: a GitHub login/org list and a Forgejo one
	// can legitimately differ.
	GitHub github.Config
	// Forgejo is the Forgejo instance configuration, used when
	// ProviderType is "forgejo".
	Forgejo forgejo.Config

	// NotifierType selects which chat destination delivers notifications.
	// Empty is equivalent to "slack", the only implementation today.
	NotifierType string
	// Slack is the notification delivery configuration (REQ-013/REQ-014).
	Slack slack.Config

	// ThreadStoreTableName is the DynamoDB table used to group a PR's
	// notifications into one Slack thread (REQ-015). Required when
	// Slack.Method is bot_token; unused for incoming_webhook, which can't
	// thread (REQ-017).
	ThreadStoreTableName string
}

// Load reads Config from environment variables, returning an error naming
// every missing or invalid required value.
func Load() (Config, error) {
	var errs []string
	req := func(name string) string {
		v := os.Getenv(name)
		if v == "" {
			errs = append(errs, name)
		}
		return v
	}
	orgAllowlist := func(csv string) map[string]bool {
		allowlist := map[string]bool{}
		for _, org := range strings.Split(csv, ",") {
			org = strings.TrimSpace(org)
			if org != "" {
				allowlist[org] = true
			}
		}
		return allowlist
	}

	cfg := Config{}

	cfg.ProviderType = os.Getenv("PROVIDER_TYPE")
	switch cfg.ProviderType {
	case "", "github":
		cfg.GitHub = github.Config{
			WebhookSecret: req("GITHUB_WEBHOOK_SECRET"),
			AppID:         req("GITHUB_APP_ID"),
			AppPrivateKey: []byte(req("GITHUB_APP_PRIVATE_KEY")),
			Username:      req("GITHUB_USERNAME"),
			OrgAllowlist:  orgAllowlist(req("GITHUB_ORG_ALLOWLIST")),
		}
	case "forgejo":
		cfg.Forgejo = forgejo.Config{
			BaseURL:       req("FORGEJO_BASE_URL"),
			Token:         req("FORGEJO_TOKEN"),
			WebhookSecret: req("FORGEJO_WEBHOOK_SECRET"),
			Username:      req("FORGEJO_USERNAME"),
			OrgAllowlist:  orgAllowlist(req("FORGEJO_ORG_ALLOWLIST")),
		}
	default:
		errs = append(errs, fmt.Sprintf("PROVIDER_TYPE=%q (must be %q or %q)", cfg.ProviderType, "github", "forgejo"))
	}

	cfg.NotifierType = os.Getenv("NOTIFIER_TYPE")
	switch cfg.NotifierType {
	case "", "slack":
	default:
		errs = append(errs, fmt.Sprintf("NOTIFIER_TYPE=%q (must be %q)", cfg.NotifierType, "slack"))
	}

	method := slack.Method(req("SLACK_DELIVERY_METHOD"))
	cfg.Slack.Method = method
	switch method {
	case slack.MethodBotToken:
		cfg.Slack.BotToken = req("SLACK_BOT_TOKEN")
		cfg.Slack.Target = req("SLACK_TARGET")
		cfg.ThreadStoreTableName = req("THREAD_STORE_TABLE_NAME")
	case slack.MethodIncomingWebhook:
		cfg.Slack.WebhookURL = req("SLACK_WEBHOOK_URL")
	default:
		if method != "" {
			errs = append(errs, fmt.Sprintf("SLACK_DELIVERY_METHOD=%q (must be %q or %q)", method, slack.MethodBotToken, slack.MethodIncomingWebhook))
		}
	}

	if len(errs) > 0 {
		return Config{}, errors.New("config: missing/invalid required values: " + strings.Join(errs, ", "))
	}
	return cfg, nil
}
