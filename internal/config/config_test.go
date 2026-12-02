package config

import (
	"strings"
	"testing"
)

// clearAllConfigEnv sets every env var Load reads to "" via t.Setenv, so
// each test starts from a known-clean slate regardless of the real
// process environment, then individual tests override just what they need.
func clearAllConfigEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"PROVIDER_TYPE", "PROVIDER_COUNT",
		"GITHUB_WEBHOOK_SECRET", "GITHUB_APP_ID", "GITHUB_APP_PRIVATE_KEY", "GITHUB_USERNAME", "GITHUB_ORG_ALLOWLIST", "GITHUB_BASE_URL",
		"FORGEJO_BASE_URL", "FORGEJO_TOKEN", "FORGEJO_WEBHOOK_SECRET", "FORGEJO_USERNAME", "FORGEJO_ORG_ALLOWLIST",
		"PROVIDER_1_NAME", "PROVIDER_1_TYPE", "PROVIDER_1_WEBHOOK_SECRET", "PROVIDER_1_APP_ID", "PROVIDER_1_APP_PRIVATE_KEY", "PROVIDER_1_USERNAME", "PROVIDER_1_ORG_ALLOWLIST", "PROVIDER_1_BASE_URL",
		"PROVIDER_2_NAME", "PROVIDER_2_TYPE", "PROVIDER_2_BASE_URL", "PROVIDER_2_TOKEN", "PROVIDER_2_WEBHOOK_SECRET", "PROVIDER_2_USERNAME", "PROVIDER_2_ORG_ALLOWLIST",
		"NOTIFIER_TYPE", "NOTIFIER_COUNT",
		"SLACK_DELIVERY_METHOD", "SLACK_BOT_TOKEN", "SLACK_TARGET", "SLACK_WEBHOOK_URL",
		"NOTIFIER_1_NAME", "NOTIFIER_1_TYPE", "NOTIFIER_1_DELIVERY_METHOD", "NOTIFIER_1_BOT_TOKEN", "NOTIFIER_1_TARGET", "NOTIFIER_1_WEBHOOK_URL",
		"NOTIFIER_2_NAME", "NOTIFIER_2_TYPE", "NOTIFIER_2_DELIVERY_METHOD", "NOTIFIER_2_BOT_TOKEN", "NOTIFIER_2_TARGET", "NOTIFIER_2_WEBHOOK_URL",
		"THREAD_STORE_TABLE_NAME",
	} {
		t.Setenv(name, "")
	}
}

func TestLoad_LegacyGitHubSingleInstance(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("GITHUB_WEBHOOK_SECRET", "whsecret")
	t.Setenv("GITHUB_APP_ID", "123")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "pem-bytes")
	t.Setenv("GITHUB_USERNAME", "emmahsax")
	t.Setenv("GITHUB_ORG_ALLOWLIST", "acme, other-org")
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if len(cfg.Providers) != 1 {
		t.Fatalf("expected 1 provider, got %d: %+v", len(cfg.Providers), cfg.Providers)
	}
	p := cfg.Providers[0]
	if p.Type != "github" || p.Name != "github" {
		t.Errorf("provider Type/Name = %q/%q, want github/github (Name defaults to Type)", p.Type, p.Name)
	}
	if p.GitHub.Username != "emmahsax" || !p.GitHub.OrgAllowlist["acme"] || !p.GitHub.OrgAllowlist["other-org"] {
		t.Errorf("GitHub config = %+v", p.GitHub)
	}
	if p.GitHub.BaseURL != "" {
		t.Errorf("expected empty BaseURL (optional), got %q", p.GitHub.BaseURL)
	}

	if len(cfg.Notifiers) != 1 || cfg.Notifiers[0].Type != "slack" || cfg.Notifiers[0].Name != "slack" {
		t.Errorf("expected 1 notifier of type/name slack, got %+v", cfg.Notifiers)
	}
	if cfg.ThreadStoreTableName != "" {
		t.Errorf("expected no required thread store table for incoming_webhook delivery, got %q", cfg.ThreadStoreTableName)
	}
}

func TestLoad_LegacyForgejoSingleInstance(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("PROVIDER_TYPE", "forgejo")
	t.Setenv("FORGEJO_BASE_URL", "https://forgejo.example.com")
	t.Setenv("FORGEJO_TOKEN", "tok")
	t.Setenv("FORGEJO_WEBHOOK_SECRET", "whsecret")
	t.Setenv("FORGEJO_USERNAME", "emmahsax")
	t.Setenv("FORGEJO_ORG_ALLOWLIST", "acme")
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Type != "forgejo" {
		t.Fatalf("expected 1 forgejo provider, got %+v", cfg.Providers)
	}
	if cfg.Providers[0].Forgejo.BaseURL != "https://forgejo.example.com" {
		t.Errorf("Forgejo config = %+v", cfg.Providers[0].Forgejo)
	}
}

func TestLoad_UnrecognizedProviderType_Legacy(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("PROVIDER_TYPE", "bitbucket")
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	_, err := Load()
	if err == nil {
		t.Fatal("expected an error for an unrecognized PROVIDER_TYPE")
	}
	if !strings.Contains(err.Error(), "PROVIDER_TYPE=") {
		t.Errorf("error should reference PROVIDER_TYPE (not e.g. a type-prefixed var name), got: %v", err)
	}
}

func TestLoad_MultiInstanceProviders(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("PROVIDER_COUNT", "2")
	t.Setenv("PROVIDER_1_NAME", "work-github")
	t.Setenv("PROVIDER_1_TYPE", "github")
	t.Setenv("PROVIDER_1_WEBHOOK_SECRET", "whsecret1")
	t.Setenv("PROVIDER_1_APP_ID", "123")
	t.Setenv("PROVIDER_1_APP_PRIVATE_KEY", "pem-bytes")
	t.Setenv("PROVIDER_1_USERNAME", "emmahsax")
	t.Setenv("PROVIDER_1_ORG_ALLOWLIST", "acme")
	t.Setenv("PROVIDER_1_BASE_URL", "https://github.enterprise.example.com/api/v3")
	t.Setenv("PROVIDER_2_NAME", "homelab-forgejo")
	t.Setenv("PROVIDER_2_TYPE", "forgejo")
	t.Setenv("PROVIDER_2_BASE_URL", "https://forgejo.example.com")
	t.Setenv("PROVIDER_2_TOKEN", "tok")
	t.Setenv("PROVIDER_2_WEBHOOK_SECRET", "whsecret2")
	t.Setenv("PROVIDER_2_USERNAME", "emmahsax")
	t.Setenv("PROVIDER_2_ORG_ALLOWLIST", "homelab")
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.Providers) != 2 {
		t.Fatalf("expected 2 providers, got %d: %+v", len(cfg.Providers), cfg.Providers)
	}
	if cfg.Providers[0].Name != "work-github" || cfg.Providers[0].Type != "github" {
		t.Errorf("provider 1 = %+v", cfg.Providers[0])
	}
	if cfg.Providers[0].GitHub.BaseURL != "https://github.enterprise.example.com/api/v3" {
		t.Errorf("provider 1 GitHub.BaseURL = %q", cfg.Providers[0].GitHub.BaseURL)
	}
	if cfg.Providers[1].Name != "homelab-forgejo" || cfg.Providers[1].Type != "forgejo" {
		t.Errorf("provider 2 = %+v", cfg.Providers[1])
	}
	if cfg.Providers[1].Forgejo.Token != "tok" {
		t.Errorf("provider 2 Forgejo.Token = %q", cfg.Providers[1].Forgejo.Token)
	}
}

func TestLoad_ProviderCountSet_IgnoresLegacyVars(t *testing.T) {
	clearAllConfigEnv(t)
	// Legacy vars are set but should be entirely ignored once PROVIDER_COUNT
	// opts into multi-instance mode — only PROVIDER_1_* should be read.
	t.Setenv("PROVIDER_TYPE", "forgejo")
	t.Setenv("FORGEJO_TOKEN", "should-not-be-read")
	t.Setenv("PROVIDER_COUNT", "1")
	t.Setenv("PROVIDER_1_NAME", "only")
	t.Setenv("PROVIDER_1_TYPE", "github")
	t.Setenv("PROVIDER_1_WEBHOOK_SECRET", "whsecret")
	t.Setenv("PROVIDER_1_APP_ID", "123")
	t.Setenv("PROVIDER_1_APP_PRIVATE_KEY", "pem-bytes")
	t.Setenv("PROVIDER_1_USERNAME", "emmahsax")
	t.Setenv("PROVIDER_1_ORG_ALLOWLIST", "acme")
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Type != "github" || cfg.Providers[0].Name != "only" {
		t.Fatalf("expected the single indexed github provider, not the legacy forgejo one, got %+v", cfg.Providers)
	}
}

func TestLoad_ProviderCountInvalid(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("PROVIDER_COUNT", "not-a-number")

	_, err := Load()
	if err == nil {
		t.Fatal("expected an error for a non-numeric PROVIDER_COUNT")
	}
	if !strings.Contains(err.Error(), "PROVIDER_COUNT=") {
		t.Errorf("error should reference PROVIDER_COUNT, got: %v", err)
	}
}

func TestLoad_UnrecognizedProviderType_Indexed(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("PROVIDER_COUNT", "1")
	t.Setenv("PROVIDER_1_TYPE", "bitbucket")
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	_, err := Load()
	if err == nil {
		t.Fatal("expected an error for an unrecognized PROVIDER_1_TYPE")
	}
	if !strings.Contains(err.Error(), "PROVIDER_1_TYPE=") {
		t.Errorf("error should reference PROVIDER_1_TYPE, got: %v", err)
	}
}

func TestLoad_MultiInstanceNotifiers(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("GITHUB_WEBHOOK_SECRET", "whsecret")
	t.Setenv("GITHUB_APP_ID", "123")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "pem-bytes")
	t.Setenv("GITHUB_USERNAME", "emmahsax")
	t.Setenv("GITHUB_ORG_ALLOWLIST", "acme")
	t.Setenv("NOTIFIER_COUNT", "2")
	t.Setenv("NOTIFIER_1_NAME", "main-channel")
	t.Setenv("NOTIFIER_1_TYPE", "slack")
	t.Setenv("NOTIFIER_1_DELIVERY_METHOD", "bot_token")
	t.Setenv("NOTIFIER_1_BOT_TOKEN", "xoxb-1")
	t.Setenv("NOTIFIER_1_TARGET", "C123")
	t.Setenv("NOTIFIER_2_NAME", "webhook-channel")
	t.Setenv("NOTIFIER_2_TYPE", "slack")
	t.Setenv("NOTIFIER_2_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("NOTIFIER_2_WEBHOOK_URL", "https://hooks.slack.test/xyz")
	t.Setenv("THREAD_STORE_TABLE_NAME", "pr-threads")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.Notifiers) != 2 {
		t.Fatalf("expected 2 notifiers, got %d: %+v", len(cfg.Notifiers), cfg.Notifiers)
	}
	if cfg.Notifiers[0].Name != "main-channel" || cfg.Notifiers[0].Slack.BotToken != "xoxb-1" {
		t.Errorf("notifier 1 = %+v", cfg.Notifiers[0])
	}
	if cfg.Notifiers[1].Name != "webhook-channel" || cfg.Notifiers[1].Slack.WebhookURL != "https://hooks.slack.test/xyz" {
		t.Errorf("notifier 2 = %+v", cfg.Notifiers[1])
	}
	if cfg.ThreadStoreTableName != "pr-threads" {
		t.Errorf("expected thread store table required since one notifier uses bot_token, got %q", cfg.ThreadStoreTableName)
	}
}

func TestLoad_ThreadStoreTableNotRequiredWithoutBotToken(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("GITHUB_WEBHOOK_SECRET", "whsecret")
	t.Setenv("GITHUB_APP_ID", "123")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "pem-bytes")
	t.Setenv("GITHUB_USERNAME", "emmahsax")
	t.Setenv("GITHUB_ORG_ALLOWLIST", "acme")
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ThreadStoreTableName != "" {
		t.Errorf("expected ThreadStoreTableName to stay empty when no notifier needs threading, got %q", cfg.ThreadStoreTableName)
	}
}

func TestLoad_MissingRequiredField(t *testing.T) {
	clearAllConfigEnv(t)
	t.Setenv("GITHUB_APP_ID", "123")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "pem-bytes")
	t.Setenv("GITHUB_USERNAME", "emmahsax")
	// GITHUB_WEBHOOK_SECRET intentionally left unset.
	t.Setenv("SLACK_DELIVERY_METHOD", "incoming_webhook")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/abc")

	_, err := Load()
	if err == nil {
		t.Fatal("expected an error for a missing required field")
	}
	if !strings.Contains(err.Error(), "GITHUB_WEBHOOK_SECRET") {
		t.Errorf("error should name the missing var, got: %v", err)
	}
}
