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
	"strconv"
	"strings"

	"github.com/emmahsax/github-pr-slack-notifier/internal/notifier/slack"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider/forgejo"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider/github"
)

// ProviderInstance is one configured git-hosting platform to watch. Name
// is a free-form identifier (defaults to Type when unset) used only to
// namespace thread-store keys between instances — never parsed or
// otherwise interpreted. Exactly one of GitHub/Forgejo is meaningful,
// selected by Type.
type ProviderInstance struct {
	Name    string
	Type    string // "github" | "forgejo"
	GitHub  github.Config
	Forgejo forgejo.Config
}

// NotifierInstance is one configured chat destination to deliver
// notifications to. Name is a free-form identifier (defaults to Type when
// unset) used only to namespace thread-store keys between instances.
type NotifierInstance struct {
	Name  string
	Type  string // "slack" (only implementation today)
	Slack slack.Config
}

type Config struct {
	// Providers is every git-hosting platform instance this deployment
	// watches simultaneously. Always has at least one entry after Load().
	Providers []ProviderInstance
	// Notifiers is every chat destination this deployment fans a
	// notification out to simultaneously. Always has at least one entry
	// after Load().
	Notifiers []NotifierInstance

	// ThreadStoreTableName is the single DynamoDB table shared by every
	// notifier instance that needs threading (REQ-015) — each instance's
	// rows are namespaced by threadstore.Key, so one table serves all of
	// them. Required when at least one notifier instance uses bot_token
	// delivery; unused otherwise.
	ThreadStoreTableName string
}

// Load reads Config from environment variables, returning an error naming
// every missing or invalid required value.
//
// Providers and notifiers are each configured one of two ways, chosen
// independently: the legacy single-instance scheme (PROVIDER_TYPE plus
// flat GITHUB_*/FORGEJO_* vars; NOTIFIER_TYPE plus flat SLACK_* vars) —
// unchanged since this was the only scheme, so no existing deployment's
// env vars need to change — or, when PROVIDER_COUNT/NOTIFIER_COUNT is set,
// an indexed multi-instance scheme (PROVIDER_<i>_NAME/TYPE/..., 1-based)
// that's read instead of (not merged with) the legacy vars.
func Load() (Config, error) {
	var errs []string
	req := func(name string) string {
		v := os.Getenv(name)
		if v == "" {
			errs = append(errs, name)
		}
		return v
	}
	get := os.Getenv

	cfg := Config{}

	providers, providerErrs := loadProviders(req, get)
	errs = append(errs, providerErrs...)
	cfg.Providers = providers

	notifiers, notifierErrs := loadNotifiers(req, get)
	errs = append(errs, notifierErrs...)
	cfg.Notifiers = notifiers

	needsThreadStore := false
	for _, n := range cfg.Notifiers {
		if n.Slack.Method == slack.MethodBotToken {
			needsThreadStore = true
			break
		}
	}
	if needsThreadStore {
		cfg.ThreadStoreTableName = req("THREAD_STORE_TABLE_NAME")
	}

	if len(errs) > 0 {
		return Config{}, errors.New("config: missing/invalid required values: " + strings.Join(errs, ", "))
	}
	return cfg, nil
}

func parseOrgAllowlist(csv string) map[string]bool {
	allowlist := map[string]bool{}
	for _, org := range strings.Split(csv, ",") {
		org = strings.TrimSpace(org)
		if org != "" {
			allowlist[org] = true
		}
	}
	return allowlist
}

// positiveCount reads name as a positive integer count, reporting
// (0, false) when unset (the legacy single-instance scheme applies) and
// an error when set but not a positive integer — an explicit opt-in to
// multi-instance mode is assumed to mean it, so a malformed count fails
// loudly rather than silently falling back to the legacy scheme.
func positiveCount(name string) (int, string) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, ""
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Sprintf("%s=%q (must be a positive integer)", name, raw)
	}
	return n, ""
}

// buildProviderInstance constructs a ProviderInstance of typ, reading
// each field as fieldPrefix+FIELD via req/get — callers supply fieldPrefix
// differently for the legacy flat scheme ("GITHUB_"/"FORGEJO_", type
// already implied by which prefix is used) vs. the indexed multi-instance
// scheme ("PROVIDER_<i>_", shared across types since typ comes from
// PROVIDER_<i>_TYPE instead). typeVarName is the actual env var name typ
// was read from, used only to phrase an "unrecognized type" error
// correctly — it's unrelated to fieldPrefix in the legacy scheme (typ
// comes from bare PROVIDER_TYPE, but fieldPrefix is per-type GITHUB_/FORGEJO_).
func buildProviderInstance(name, typ, typeVarName, fieldPrefix string, req, get func(string) string) (ProviderInstance, []string) {
	inst := ProviderInstance{Name: name, Type: typ}
	var errs []string
	switch typ {
	case "github":
		inst.GitHub = github.Config{
			BaseURL:       get(fieldPrefix + "BASE_URL"), // optional; empty means api.github.com
			WebhookSecret: req(fieldPrefix + "WEBHOOK_SECRET"),
			AppID:         req(fieldPrefix + "APP_ID"),
			AppPrivateKey: []byte(req(fieldPrefix + "APP_PRIVATE_KEY")),
			Username:      req(fieldPrefix + "USERNAME"),
			OrgAllowlist:  parseOrgAllowlist(req(fieldPrefix + "ORG_ALLOWLIST")),
		}
	case "forgejo":
		inst.Forgejo = forgejo.Config{
			BaseURL:       req(fieldPrefix + "BASE_URL"),
			Token:         req(fieldPrefix + "TOKEN"),
			WebhookSecret: req(fieldPrefix + "WEBHOOK_SECRET"),
			Username:      req(fieldPrefix + "USERNAME"),
			OrgAllowlist:  parseOrgAllowlist(req(fieldPrefix + "ORG_ALLOWLIST")),
		}
	default:
		errs = append(errs, fmt.Sprintf("%s=%q (must be %q or %q)", typeVarName, typ, "github", "forgejo"))
	}
	return inst, errs
}

func legacyProviderFieldPrefix(typ string) string {
	switch typ {
	case "forgejo":
		return "FORGEJO_"
	default:
		return "GITHUB_" // "github" or "" (defaulted below) both read the GitHub-prefixed vars
	}
}

func loadProviders(req, get func(string) string) ([]ProviderInstance, []string) {
	count, countErr := positiveCount("PROVIDER_COUNT")
	if countErr != "" {
		return nil, []string{countErr}
	}

	if count == 0 {
		typ := os.Getenv("PROVIDER_TYPE")
		if typ == "" {
			typ = "github"
		}
		inst, errs := buildProviderInstance(typ, typ, "PROVIDER_TYPE", legacyProviderFieldPrefix(typ), req, get)
		return []ProviderInstance{inst}, errs
	}

	var instances []ProviderInstance
	var errs []string
	for i := 1; i <= count; i++ {
		prefix := fmt.Sprintf("PROVIDER_%d_", i)
		typ := os.Getenv(prefix + "TYPE")
		name := os.Getenv(prefix + "NAME")
		if name == "" {
			name = typ
		}
		inst, instErrs := buildProviderInstance(name, typ, prefix+"TYPE", prefix, req, get)
		instances = append(instances, inst)
		errs = append(errs, instErrs...)
	}
	return instances, errs
}

func buildNotifierInstance(name, typ, typeVarName, fieldPrefix string, req, get func(string) string) (NotifierInstance, []string) {
	inst := NotifierInstance{Name: name, Type: typ}
	var errs []string
	switch typ {
	case "slack":
		method := slack.Method(req(fieldPrefix + "DELIVERY_METHOD"))
		cfg := slack.Config{Method: method}
		switch method {
		case slack.MethodBotToken:
			cfg.BotToken = req(fieldPrefix + "BOT_TOKEN")
			cfg.Target = req(fieldPrefix + "TARGET")
		case slack.MethodIncomingWebhook:
			cfg.WebhookURL = req(fieldPrefix + "WEBHOOK_URL")
		default:
			if method != "" {
				errs = append(errs, fmt.Sprintf("%sDELIVERY_METHOD=%q (must be %q or %q)", fieldPrefix, method, slack.MethodBotToken, slack.MethodIncomingWebhook))
			}
		}
		inst.Slack = cfg
	default:
		errs = append(errs, fmt.Sprintf("%s=%q (must be %q)", typeVarName, typ, "slack"))
	}
	return inst, errs
}

func loadNotifiers(req, get func(string) string) ([]NotifierInstance, []string) {
	count, countErr := positiveCount("NOTIFIER_COUNT")
	if countErr != "" {
		return nil, []string{countErr}
	}

	if count == 0 {
		typ := os.Getenv("NOTIFIER_TYPE")
		if typ == "" {
			typ = "slack"
		}
		inst, errs := buildNotifierInstance(typ, typ, "NOTIFIER_TYPE", "SLACK_", req, get)
		return []NotifierInstance{inst}, errs
	}

	var instances []NotifierInstance
	var errs []string
	for i := 1; i <= count; i++ {
		prefix := fmt.Sprintf("NOTIFIER_%d_", i)
		typ := os.Getenv(prefix + "TYPE")
		name := os.Getenv(prefix + "NAME")
		if name == "" {
			name = typ
		}
		inst, instErrs := buildNotifierInstance(name, typ, prefix+"TYPE", prefix, req, get)
		instances = append(instances, inst)
		errs = append(errs, instErrs...)
	}
	return instances, errs
}
