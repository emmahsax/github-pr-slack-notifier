variable "git_providers" {
  description = "Every git-hosting platform instance this deployment watches, simultaneously — at least one required. Each entry's `type` (\"github\" or \"forgejo\") selects which fields apply: github uses app_id/app_private_key/org_allowlist/username/webhook_secret, plus an optional base_url for a GitHub Enterprise Server instance (empty means api.github.com — UNTESTED against a real GHES instance, written from GitHub's documented API base path convention, not verified against a live deployment); forgejo uses base_url (required)/org_allowlist/token/username/webhook_secret. One wide object type covers both since Terraform requires a single uniform schema per list element; unused fields for a given type are simply left at their empty default. `name` is a free-form identifier (defaults to `type` if left empty) used only to namespace thread-store state between instances — never parsed. Marked sensitive as a whole because app_private_key/webhook_secret/token are real secrets — Terraform can't mark sensitivity per-attribute within an object, so this also hides non-secret sibling attributes (app_id, name, org_allowlist, type, username) from plan output by default; locals.tf unwraps the first entry's username via nonsensitive() specifically because it also feeds var.owner's default (GUD-004/GUD-006), in turn used in the Description/Owner tags — resource naming uses the separate, opt-in resource_name_suffix variable instead, not this username."
  sensitive   = true
  type = list(object({
    app_id          = optional(string, "")
    app_private_key = optional(string, "")
    base_url        = optional(string, "")
    name            = optional(string, "")
    org_allowlist   = optional(list(string), [])
    token           = optional(string, "")
    type            = string
    username        = optional(string, "")
    webhook_secret  = optional(string, "")
  }))

  validation {
    condition     = length(var.git_providers) > 0
    error_message = "At least one git_providers entry is required."
  }
  validation {
    condition     = alltrue([for p in var.git_providers : contains(["github", "forgejo"], p.type)])
    error_message = "Each git_providers[].type must be \"github\" or \"forgejo\"."
  }
  validation {
    condition     = alltrue([for p in var.git_providers : p.type != "github" || (p.app_id != "" && p.app_private_key != "" && p.webhook_secret != "" && p.username != "")])
    error_message = "Each github-type git_providers entry requires app_id, app_private_key, webhook_secret, and username (base_url is optional, for GitHub Enterprise Server)."
  }
  validation {
    condition     = alltrue([for p in var.git_providers : p.type != "forgejo" || (p.base_url != "" && p.token != "" && p.webhook_secret != "" && p.username != "")])
    error_message = "Each forgejo-type git_providers entry requires base_url, token, webhook_secret, and username."
  }
}

variable "iam_role_name" {
  default     = null
  description = "Name of the Lambda's IAM role. Defaults to PascalCase(resource_name) + \"Role\" (e.g. \"PrNotifierRole\"), matching this repo's IAM naming convention."
  type        = string
}

variable "lambda_function_name" {
  default     = null
  description = "Name of the Lambda function. Defaults to resource_name as-is."
  type        = string
}

variable "lambda_source" {
  default     = {}
  description = "Controls where the Lambda's code comes from, via three priority tiers evaluated in order: (1) `zip_path` (default `\"../../dist/lambda.zip\"`, i.e. `task build`'s output) resolves to a real local file — always wins, an explicit \"I'm actively changing the code and testing it\" signal, so it overrides everything else even if `github_release_version` is also set. (2) `zip_path` doesn't resolve to a file, and `github_release_version` (default `null`) is non-null — the module downloads that git tag's `lambda.zip` GitHub Release asset from `github_release_repo` itself, for appliers with no local build at all (e.g. a non-interactive CI/Spacelift runner); leaving `github_release_version` null disables this tier entirely. (3) `zip_path` doesn't resolve AND `github_release_version` is `null` — the module falls back to whatever code is already deployed, making `plan`/`apply` a silent no-op; this is also what a first-ever apply falls back to if it has neither a local build nor `github_release_version` set, and since no function exists yet to fall back to, that first apply fails. `github_release_repo` (default `\"emmahsax/pr-notifier\"`) is the GitHub \"owner/repo\" `github_release_version`'s tag lives in — override it if you're running from a fork (this repo's README explicitly invites forking), otherwise you'll silently deploy someone else's build instead of yours; it has no effect when `github_release_version` is null. Keep `github_release_version` in sync with whatever tag this module call's own `source = \"...?ref=<tag>\"` is pinned to — Terraform can't read its own source ref, AND `source` itself must be a literal string (Terraform resolves a module's source address during `terraform init`, before any locals/variables are evaluated, so not even a shared `local` can bridge the two), so both have to be set to the same literal value by hand, independently, rather than one being inferred from or generated by the other. Whichever of `zip_path` or `github_release_version` is active mirrors its zip's bytes into Terraform state (see `lambda_deploy.tf`) — expect a plan/state-size cost proportional to the zip's size (a few MB) on every apply where either is active, even when the content hasn't changed. `github_release_version` specifically also costs a real network fetch on every single `plan`/`apply` where it's set, since Terraform re-fetches data sources on every plan regardless of whether the version changed; `zip_path` has no such recurring cost, since reading a local file at plan time isn't a data source."
  type = object({
    github_release_repo    = optional(string, "emmahsax/pr-notifier")
    github_release_version = optional(string)
    zip_path               = optional(string, "../../dist/lambda.zip")
  })
}

variable "notifiers" {
  description = "Every chat destination this deployment fans a notification out to, simultaneously — at least one required. `type` is \"slack\" (the only implementation today). `delivery_method` is \"bot_token\" (chat.postMessage, supports threading per REQ-015 — requires bot_token/target) or \"incoming_webhook\" (fixed-channel webhook, always flat messages per REQ-017 — requires webhook_url). Marked sensitive as a whole for the same reason as git_providers (bot_token/webhook_url are real secrets)."
  sensitive   = true
  type = list(object({
    bot_token       = optional(string, "")
    delivery_method = optional(string, "")
    name            = optional(string, "")
    target          = optional(string, "")
    type            = string
    webhook_url     = optional(string, "")
  }))

  validation {
    condition     = length(var.notifiers) > 0
    error_message = "At least one notifiers entry is required."
  }
  validation {
    condition     = alltrue([for n in var.notifiers : n.type == "slack"])
    error_message = "Each notifiers[].type must be \"slack\" (the only implementation today)."
  }
  validation {
    condition     = alltrue([for n in var.notifiers : contains(["bot_token", "incoming_webhook"], n.delivery_method)])
    error_message = "Each notifiers[].delivery_method must be \"bot_token\" or \"incoming_webhook\"."
  }
  validation {
    condition     = alltrue([for n in var.notifiers : n.delivery_method != "bot_token" || (n.bot_token != "" && n.target != "")])
    error_message = "Each bot_token notifiers entry requires bot_token and target."
  }
  validation {
    condition     = alltrue([for n in var.notifiers : n.delivery_method != "incoming_webhook" || n.webhook_url != ""])
    error_message = "Each incoming_webhook notifiers entry requires webhook_url."
  }
}

variable "owner" {
  default     = ""
  description = "Identifies who owns/deployed this instance, for the auto-generated Owner/Description tags (GUD-004) — not necessarily a git login; any value meaningful to whoever needs to find and contact the deployer (an email, a team name, etc). Defaults to the first configured git_providers entry's username when left empty, since that's the right identity in the common single-deployer case — override when that default doesn't make sense (e.g. the first entry is a Forgejo instance whose username isn't the actual deployer's identity)."
  type        = string
}

variable "resource_name" {
  default     = null
  description = "Base logical name for this deployment. Used directly as the Lambda function name, and to derive default names for every other resource (IAM role/policy, DynamoDB table) — override any of those individually via their own *_name variable below if you don't want the derived default. Defaults to \"pr-notifier\", or \"pr-notifier-<resource_name_suffix>\" if var.resource_name_suffix is set (see that variable) — set a suffix if deploying more than one instance of this module into the same AWS account, to avoid a name collision."
  type        = string
}

variable "resource_name_suffix" {
  default     = ""
  description = "Optional suffix appended to every resource's default name (Lambda, IAM role/policy, DynamoDB table) — e.g. \"emma-sax\" produces \"pr-notifier-emma-sax\" (dash-case) / \"PrNotifierEmmaSaxRole\" (PascalCase). Empty (default) produces bare \"pr-notifier\"/\"PrNotifierRole\". Opt-in rather than automatically derived from a git_providers entry's username (unlike var.owner/the Description/Owner tags) — set this if deploying more than one instance of this module into the same AWS account, to avoid a resource-name collision. Each individual resource's own *_name variable (resource_name, lambda_function_name, iam_role_name, thread_store_policy_name, thread_store_table_name) still overrides this suffix entirely for that one resource."
  type        = string
}

variable "tags" {
  default     = {}
  description = "Tags merged into every resource this module creates. Description/ManagedBy/Owner/Region get sensible defaults automatically (see locals.tf) if not set here, and can be overridden by setting the same key — e.g. tags = { Owner = \"someone-else\", Environment = \"Personal\" }. Name/ResourceType can never be overridden here; they always reflect the actual resource."
  type        = map(string)

  validation {
    # AWS tag values only allow letters/numbers/spaces plus . : / = + - @
    # (IAM's error on an invalid tag value spells out the exact regex) — no
    # commas or other punctuation, and this applies across AWS services,
    # not just IAM, so every value is checked regardless of key.
    condition     = alltrue([for v in values(var.tags) : can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+\\-@]*$", v))])
    error_message = "All tag values must only contain characters valid in AWS tags: letters, numbers, spaces, and . : / = + - @ (no commas or other punctuation)."
  }
}

variable "thread_store_policy_name" {
  default     = null
  description = "Name of the IAM inline policy granting the Lambda access to the thread-store DynamoDB table (only created when any notifiers entry uses bot_token delivery). Defaults to PascalCase(resource_name) + \"ThreadStorePolicy\"."
  type        = string
}

variable "thread_store_table_name" {
  default     = null
  description = "Name of the DynamoDB table grouping a PR's notifications into one Slack thread (only created when any notifiers entry uses bot_token delivery). Defaults to resource_name + \"-threads\"."
  type        = string
}
