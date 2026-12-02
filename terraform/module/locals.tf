# This module takes secret VALUES directly (per-entry app_private_key/
# webhook_secret/token in git_providers, bot_token/webhook_url in
# notifiers — all sensitive) rather than reading them from any specific
# backend itself. That keeps the module
# agnostic to how a consumer sources/stores plaintext secrets — SSM
# Parameter Store, SOPS-encrypted tfvars, Vault, whatever — it's the
# consumer's job to resolve a value and pass it in. The Lambda's own IAM
# role never needs any secrets-backend read permission either way. These
# values do land in Terraform state in plaintext, same as any other
# resource attribute — restrict state storage access accordingly.

locals {
  # active_username is the first configured git_providers entry's username
  # — the default identity for local.owner when var.owner is unset (the
  # common single-deployer case). Wrapped in nonsensitive() because
  # git_providers is marked sensitive as a whole (variables.tf) — without
  # this, deriving this non-sensitive value from something inside a
  # sensitive object would be a hard Terraform error, not just a
  # plan-output redaction (same pattern outputs.tf already uses for
  # var.notifiers' delivery_method).
  active_username = nonsensitive(var.git_providers[0].username)

  # owner identifies who owns/deployed this instance, for the
  # auto-generated Description/Owner tags (GUD-004). Defaults to
  # active_username when var.owner is unset — a known minor cosmetic
  # limitation if git_providers[0] happens to be a Forgejo entry whose
  # username isn't a meaningful "owner" identity; override var.owner
  # directly in that case.
  owner = var.owner != "" ? var.owner : local.active_username

  # needs_thread_store is true when any configured notifier instance uses
  # bot_token delivery (the only method that can thread, REQ-015/REQ-017)
  # — gates the shared DynamoDB table/IAM policy (dynamodb.tf/iam.tf) and
  # the THREAD_STORE_TABLE_NAME env var (lambda.tf). Unwrapped here for the
  # same reason as active_username (var.notifiers is also sensitive as a
  # whole).
  needs_thread_store = anytrue([for n in nonsensitive(var.notifiers) : n.delivery_method == "bot_token"])

  # name_suffix appends var.resource_name_suffix (dash-prefixed) to every
  # resource's default name when set, or nothing when it's the default "".
  # Deliberately opt-in rather than automatically derived from a
  # git_providers entry's username like local.owner is — a username isn't
  # necessarily a sensible thing to bake into actual AWS resource names.
  name_suffix = var.resource_name_suffix != "" ? "-${var.resource_name_suffix}" : ""

  # resource_name defaults to include name_suffix so multiple instances of
  # this module can coexist in one AWS account without a name collision —
  # override var.resource_name directly if you don't want that, or set
  # var.resource_name_suffix to just change the suffix.
  resource_name = coalesce(var.resource_name, "pr-notifier${local.name_suffix}")

  # Sensible defaults so a shared/employer account deployment is
  # self-describing out of the box (GUD-004) without hand-writing ownership
  # prose — var.tags can override any of these (validated for AWS-safe tag
  # characters, see variables.tf) by setting the same key. Only Name/
  # ResourceType (set per-resource, not here) are never overridable, since
  # they must always match the actual resource. Region is informational
  # only: it does NOT configure this module's AWS provider (a child module
  # declaring its own provider would break using count/for_each on it at the
  # call site, which multi-instance deployments need) — actual region is
  # whatever the caller's default provider uses.
  default_tags = {
    # "--" instead of ", " deliberately: AWS tag values only allow
    # letters/numbers/spaces plus . : / = + - @ (IAM's error on an invalid
    # tag value spells out the exact regex) — no commas.
    Description = "PR-notification Lambda for ${local.owner} -- safe to destroy on offboarding"
    ManagedBy   = "IAC"
    Owner       = local.owner
    Region      = "us-east-2"
  }
  tags = merge(local.default_tags, var.tags)

  # IAM resource names are PascalCase (e.g. "TerrateamRole", "CustomEC2Policy")
  # while everything else (Lambda, DynamoDB, general resource Name tags) is
  # dash-case. local.resource_name is the one dash-case logical name every resource
  # name defaults from, so this converts it to PascalCase for the IAM-only
  # defaults below rather than asking consumers to type a second name just
  # to get the default right — var.iam_role_name/var.thread_store_policy_name
  # still let a consumer override it directly if they want something else.
  pascal_resource_name = join("", [for part in split("-", local.resource_name) : title(part)])

  # Every AWS resource name below has an explicit override variable
  # (default null) that falls back to a sensible name derived from
  # local.resource_name when unset. IAM names include name_suffix via
  # local.resource_name's own default, same reasoning as above.
  lambda_function_name     = coalesce(var.lambda_function_name, local.resource_name)
  iam_role_name            = coalesce(var.iam_role_name, "${local.pascal_resource_name}Role")
  thread_store_policy_name = coalesce(var.thread_store_policy_name, "${local.pascal_resource_name}ThreadStorePolicy")
  thread_store_table_name  = coalesce(var.thread_store_table_name, "${local.resource_name}-threads")

  # dist/lambda.zip is gitignored and only ever exists on whoever's machine
  # last ran `task build` — it will NOT be present for most people who plan
  # or apply this same state. Three-tier precedence, highest first: (1) a
  # real local build at var.lambda_source.zip_path — always wins, since it's
  # an explicit "I'm actively changing the code" signal; (2) var.lambda_source.github_release_version
  # set — the module downloads that tagged release's lambda.zip itself (see
  # lambda_deploy.tf) so non-interactive/CI runners don't need a local
  # build or an external pre-apply step; (3) neither set — fall back to
  # whatever hash is already deployed so this resource is a silent no-op.
  # This only fails on a genuinely first-ever apply of this module with
  # neither (1) nor (2) available, since there's no existing function yet
  # to fall back to.
  lambda_zip_exists = fileexists(var.lambda_source.zip_path)

  # filename actually uploaded to Lambda, always resolving to
  # lambda_deploy_zip_path (see lambda_deploy.tf) regardless of which tier
  # is active — referencing the winning local_file's own .filename attribute
  # (rather than the local directly) when one exists gives Terraform an
  # implicit dependency ensuring that file is actually written before
  # aws_lambda_function tries to read it. Falls through to the bare local
  # when neither local_file is active (tier 3) — same literal string either
  # way, which is what lets tier 3 be a genuine no-op (see lambda_deploy.tf).
  effective_lambda_filename = (
    length(local_file.lambda_zip_copy) > 0 ? local_file.lambda_zip_copy[0].filename :
    length(local_file.lambda_release_zip) > 0 ? local_file.lambda_release_zip[0].filename :
    local.lambda_deploy_zip_path
  )

  lambda_source_code_hash = (
    local.lambda_zip_exists ? filebase64sha256(var.lambda_source.zip_path) :
    length(local_file.lambda_release_zip) > 0 ? local_file.lambda_release_zip[0].content_base64sha256 :
    try(data.aws_lambda_function.this[0].code_sha256, null)
  )
}
