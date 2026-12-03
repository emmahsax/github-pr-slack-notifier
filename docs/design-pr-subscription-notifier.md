---
title: PR Subscription Slack Notifier
date_created: 2026-08-31
last_updated: 2026-12-02
owner: emmahsax (personal project)
authored_by: Claude Code (Anthropic AI coding agent), directed interactively by the owner
tags: [design, architecture, infrastructure, github, forgejo, slack, lambda]
---

> **Note:** This specification was drafted by an AI coding agent (Claude Code) working interactively with the repository owner throughout the design and implementation process, not hand-written from scratch by a human. Treat it accordingly — verify anything load-bearing against the actual code rather than assuming the doc is authoritative on its own.

# Introduction

This specification describes a personal, self-owned tool for Slack notifications on GitHub pull request (PR) activity, built to replace a third-party subscription-based tool the user's employer was discontinuing. The user relies heavily on this kind of notification and needs an equivalent that is cheap to run, fully portable across employers/AWS accounts, and discoverable/killable by teammates if the user is offboarded without warning.

## 1. Purpose & Scope

This document specifies the requirements, subscription/notification semantics, architecture, and ownership model for a system that watches pull requests across one or more configured git-hosting provider instances (GitHub and/or self-hosted Forgejo, simultaneously, see Section 4) and organizations, and sends the user a Slack notification when a PR they are "subscribed" to (per the rule in Section 3) receives specific activity.

**Audience**: anyone deploying or extending this system — the author, or any future implementer (human or AI) building it from scratch.

**Assumptions**:
- For a GitHub provider instance: the implementer has access to create a GitHub App under the user's personal GitHub account.
- For a Forgejo provider instance: the implementer has access to create a personal access token and configure a webhook (repository-, organization-, or system-level) on that Forgejo instance.
- The implementer has access to an AWS account and, if deploying into a company's shared account, that company's existing Terraform conventions.
- The user has a Slack workspace in which to receive notifications.
- The implementer has access to create a Slack App under the company's Slack organization.

## 2. Definitions

- **PR**: GitHub Pull Request.
- **Draft PR**: A PR with the provider's native `draft` flag set to `true`; not yet ready for review. Both GitHub and Forgejo expose this as a genuine boolean field in their API/webhook payloads (confirmed for Forgejo via its SDK's `PullRequest.Draft` field, `json:"draft"`, and via live testing) — neither relies on a title-prefix convention (e.g. Gitea's historical pre-native-draft-support "WIP:" title convention, which this codebase does not read or need).
- **Ready-for-review PR**: A PR with `draft: false`.
- **Subscription**: A user-specific, per-PR state indicating the user should be notified of further activity on that PR. Defined precisely in Section 3.
- **GitHub App**: A GitHub integration identity (distinct from a personal user account or Personal Access Token) that can be installed on one or more GitHub organizations/repositories with scoped permissions, and can be independently suspended or uninstalled.
- **Installation Access Token**: A short-lived token issued to a GitHub App for a specific installation, used to call the GitHub REST/GraphQL API.
- **Lambda Function URL**: An AWS Lambda feature that exposes a Lambda function directly over HTTPS without requiring API Gateway.
- **Thin consumer block**: A minimal Terraform `module` block that references an external module by git source and version tag, supplying only the inputs needed for a specific deployment, with no business logic duplicated locally.

## 3. Requirements, Constraints & Guidelines

### Subscription Rule

- **REQ-001**: A PR is "subscribed" for the user if and only if the user has taken at least one of the following explicit actions on that specific PR: (a) authored it, (b) pushed at least one commit to it, (c) submitted at least one review on it (any review state), (d) posted at least one comment on it (issue comment or review comment).
- **REQ-002**: Being requested as a reviewer on a PR does NOT, by itself, create a subscription.
- **REQ-003**: Being @mentioned in a PR's title, body, or any comment does NOT, by itself, create a subscription.
- **REQ-004**: Subscription state MUST be determined by querying live data via the relevant provider's own REST API at the time of an incoming event. No separate persistent subscription database is required or should be introduced.

### Notification Triggers

- **REQ-005**: Notifications MUST only be generated for PRs where `draft: false` at the time of the triggering event. Events on draft PRs MUST be ignored.
- **REQ-006**: For a subscribed, non-draft PR, the system MUST notify the user on each of the following events:
  - A new comment is posted (issue comment or PR review comment).
  - A review is submitted with state "approved".
  - A review is submitted with state "changes requested".
  - The PR is merged.
  - A label is added to the PR.
  - A label is removed from the PR.
- **CON-001**: A review submitted with state "commented" is treated as equivalent to "a new comment is posted" (its own REQ-006 bullet) since it carries the same kind of freeform feedback text, even though it isn't literally one of REQ-006's listed events — EXCEPT when that review's body is empty (or whitespace-only). GitHub creates a "commented" review with no body whenever someone adds one or more inline diff comments without also writing a top-level review summary; each inline comment already gets its own notification (see the `pull_request_review_comment` row in Section 4), so a bare, contentless "commented" review in that case MUST NOT also notify. This exception applies only to the "commented" state — "approved" and "changes requested" MUST still notify even with an empty body, since the verdict itself is the content.
- **REQ-007**: A PR transitioning from draft to ready-for-review MUST NOT itself be a notification trigger (only listed in REQ-006 events, evaluated only once non-draft).
- **REQ-022**: None of this system's notification triggers exclude the user's own actions — a review submitted by the user themself ("approved", "changes requested", or "commented"), a comment the user themself posts (issue comment or inline review comment), and a commit the user themself pushes (`synchronize`) all MUST still notify the user, same as if someone else had done it. This supersedes an earlier design where comments and pushed commits were self-excluded (REQ-001's original self-notification exclusion, see the superseded text of REQ-019) — the user explicitly asked for a complete Slack activity record of a subscribed PR, including their own actions, not just other people's. CON-001's empty-body suppression for a contentless "commented" review still applies regardless of who submitted it, including the user themself — REQ-022 only removes the *actor* exclusion, not CON-001's *content* exclusion.
- **REQ-008**: The user being requested for review, or @mentioned, MUST NOT independently trigger a notification, per REQ-002/REQ-003 (no subscription exists) — this holds even though notifying on review-requests and mentions is common behavior in similar commercial tools, which this system deliberately does NOT replicate.
- **REQ-011**: REQ-006 triggers are NOT restricted to open PRs. A merged PR remains eligible for further notifications (e.g., a comment posted after merge) as long as it is subscribed and non-draft — merging does not end a subscription or exempt the PR from future trigger events.
- **REQ-012**: Authorship alone (REQ-001a) is sufficient subscription for the "PR is merged" trigger (REQ-006) — an author MUST be notified when their own PR is merged, independent of whether they also reviewed, commented, or committed further.
- **REQ-019**: For a subscribed, non-draft PR, the system MUST notify the user when a new commit is pushed to the PR's head branch (GitHub's `pull_request` `synchronize` action), regardless of who pushed it, including the user themself (REQ-022). *Superseded text, kept for history*: earlier versions of this spec suppressed notification when the pusher was the user themself, mirroring an original self-notification exclusion also applied to comments — both exclusions were removed by REQ-022 at the user's explicit request. The pusher is identified via the webhook payload's top-level `sender`; the payload does not enumerate individual pushed commits' authors, so a force-push or a squash containing commits from multiple people is still attributed to whoever performed the push.
- **REQ-020**: For a non-draft PR, the system MUST notify the user when the PR is reopened (`pull_request` `reopened` action), but ONLY if a Slack thread already exists for that PR — not via REQ-001's normal authored/committed/reviewed/commented check. An existing thread means the user was already notified about this PR before (so they were already subscribed by definition); no thread means the user was never subscribed, and reopening alone MUST NOT newly subscribe them. This is checked regardless of who reopened it, consistent with REQ-022's no-self-exclusion rule applying system-wide.
- **REQ-021**: For a non-draft PR, the system MUST notify the user when the PR is closed without merging (`pull_request` `closed` action with `merged: false`), under the identical thread-existence condition and no-self-exclusion rule as REQ-020. A merge is also delivered as a `closed` action (with `merged: true`) but is already covered by REQ-011/REQ-012's separate "merged" trigger — REQ-021 MUST NOT additionally fire for a merge, to avoid double-notifying the same close event.
- **CON-006**: REQ-020/REQ-021's thread-existence check is only meaningful for bot-token delivery (REQ-015/REQ-016), since only that delivery method has a thread store. For incoming-webhook delivery, reopening or closing a PR MUST be a silent no-op, consistent with REQ-018's treatment of the same delivery method for title changes.

### Scope / Configuration

- **REQ-009**: The set of organizations watched per configured provider instance MUST be configurable (`org_allowlist`, a list, inside each `git_providers` entry). An empty list MUST be treated as watching no organizations — every event is rejected — not as an unrestricted "watch everything" mode; there is no such unrestricted mode.
- **REQ-010**: The system is single-user — it notifies only the deploying user. Multi-user support is an explicit non-goal at this time (see Section 12).

### Cost & Portability Constraints

- **CON-002**: The running system MUST NOT require always-on compute or paid always-on services. Only pay-per-use AWS services (Lambda, Function URL, and — for bot-token/threaded delivery — DynamoDB on-demand) are permitted.
- **CON-003**: The system MUST be redeployable to a new AWS account and a new GitHub App/Slack workspace with minimal rework — limited to swapping credentials/config and re-running Terraform, not rewriting application logic.
- **CON-004**: The Terraform module MUST NOT read secrets from any specific backend itself (see GUD-005). Whatever backend a consumer uses to store secrets, avoid AWS Secrets Manager's per-secret monthly charge if choosing one for a new deployment (SSM Parameter Store `SecureString` is free and sufficient).

### Security / Kill-Switch

- **SEC-001**: The GitHub App MUST be registered under the user's personal GitHub account, not any organization account, so that the user retains independent control (suspend/uninstall) regardless of their org membership status.
- **SEC-002**: Incoming webhook requests to the Lambda Function URL MUST be authenticated by verifying the relevant configured provider instance's own webhook HMAC signature before any further processing — GitHub's `X-Hub-Signature-256` (hex SHA-256, `sha256=`-prefixed) or Forgejo's `X-Forgejo-Signature` (hex SHA-256, unprefixed). Each configured instance's own header-extraction and signature-verification MUST be tried together as one pairing, never one instance's header format checked against a different instance's secret — see Section 4's multi-instance subsection for why this matters in practice, not just in theory.
- **SEC-003**: The deployment into any shared/employer-owned AWS account MUST be discoverable and destroyable by a third party (see GUD-004) without requiring the user's involvement.
- **SEC-004**: The GitHub App MUST request the minimum permission scope needed (read-only access to pull requests, issues/comments, and repository metadata) and subscribe only to the webhook events needed (`pull_request`, `pull_request_review`, `pull_request_review_comment`, `issue_comment`). Omitting `pull_request_review_comment` specifically means GitHub never delivers inline diff comments (`#discussion_r...` URLs) or their thread replies at all — not a processing bug, a missing subscription; there is no delivery to debug in the GitHub App's "Recent Deliveries" log when this happens, which is itself the diagnostic signal.
- **SEC-005**: A Forgejo personal access token MUST be scoped to the minimum read access needed (repository/issue/pull-request data) for whichever org(s)/repo(s) it watches, and its webhook(s) MUST subscribe only to the event types this codebase acts on: `Pull request events` → `Comments`/`Reviews`/`Modification`/`Labels`/`Synchronized`, plus `Issue events` → `Comments` (general/PR-level comments arrive via Forgejo's `issue_comment` wire event regardless of whether the underlying issue is a PR — confirmed via `internal/provider/forgejo/payload.go`'s `IssueCommentPayload.IsPull` field and live testing, not inferred). Unlike GitHub's App-installation model, a Forgejo webhook can be configured per-repository, per-organization, or (for a site admin) instance-wide as a "System webhook" — any of these works identically from the Lambda's perspective, since it only ever sees individual HTTP deliveries with no concept of which configuration level originated them; a single `git_providers` entry's one `webhook_secret` MUST be used consistently across every physical webhook feeding it, since the Lambda verifies every delivery against that one configured secret regardless of origin.

### Ownership & Repo Structure

- **GUD-001**: The portable artifact (Lambda handler code, GitHub App manifest/setup documentation, and a generic parameterized Terraform module) MUST live in a new repository under the user's personal GitHub namespace, independent of any employer's repositories. This is the canonical, reusable source.
- **GUD-002**: The Terraform module in the personal repo MUST be generic and parameterized (GitHub org allowlist, AWS deployment target, Slack credentials, etc. as input variables) with no employer-specific values hardcoded.
- **GUD-003**: Any deployment into an employer-owned AWS account MUST be done via a "thin consumer block" in that employer's Terraform repository, referencing the personal repo's module by git source and a pinned version tag. The employer repo's copy does not require duplicating module logic.
- **GUD-004**: The thin consumer block deployed into a shared employer account MUST carry a tag or description clearly identifying it as the user's personal tool and stating it is safe to destroy on the user's offboarding (e.g., `Description = "PR-notification Lambda for <owner> -- safe to destroy on offboarding"`). The module also tags every taggable resource with `Description`, `ManagedBy`, `Name`, `Owner`, `Region`, and `ResourceType` — `Name`/`ResourceType` are always derived from the actual resource and can never be overridden; `Description`/`ManagedBy`/`Owner`/`Region` all default automatically but can be overridden, all through the single `tags` variable (GUD-007), or `Owner`/`Description`'s `<owner>` specifically via the dedicated `owner` variable (GUD-006).
- **GUD-005**: The module MUST accept secret material (`app_private_key`/`webhook_secret`/`token` per `git_providers` entry; `bot_token`/`webhook_url` per `notifiers` entry) as direct sensitive input variables, not as references to a specific secrets backend (e.g. not as SSM parameter names). This keeps the module portable across whatever secrets-management convention a given consumer already uses — resolving a name/path to an actual value (via an SSM `data` source, a secrets-manager-backed variable, or otherwise) is the consumer's responsibility.
- **GUD-006**: Two separate, independently-defaulted identity concepts exist, deliberately kept apart: `owner` (a free-form input variable, default `""`) drives only the `Description`/`Owner` tags (GUD-004) and defaults to the first `git_providers` entry's username when unset; `resource_name_suffix` (also free-form, default `""`) drives `resource_name`'s default (and therefore every per-resource override — `lambda_function_name`/`iam_role_name`/`thread_store_policy_name`/`thread_store_table_name` — see GUD-009) and is empty by default, i.e. opt-in, not automatically derived from anything. `resource_name` itself was renamed from `function_name`, since it was never just the Lambda's own name — it's the one base name every other resource's default derives from (a separate `lambda_function_name` variable already exists for "the Lambda function's name specifically"). They used to be the same mechanism (a single username, automatically derived from `git_providers[0]`, feeding both tags and resource names) — split apart because a git login isn't necessarily a meaningful or desired thing to bake into actual AWS resource names, and because the single shared mechanism broke down once `git_providers[0]` could be a non-GitHub (Forgejo) entry. IAM resource names default to PascalCase, everything else to dash-case.
- **GUD-007**: All tag customization MUST go through a single `tags` input variable (a map). The module computes sensible defaults for `Description`/`ManagedBy`/`Owner`/`Region` internally and merges them with whatever the consumer supplies in `tags`, so a consumer overrides a default by setting the same key (e.g. `tags = { Owner = "someone-else" }`). Every value in `tags` MUST be validated at plan time against the AWS tag-value character set (letters, numbers, spaces, and `. : / = + - @`), since AWS tag values reject other punctuation such as commas.
- **GUD-008**: The module MUST resolve which Lambda code to deploy via exactly three priority tiers, evaluated in this order: (1) `lambda_source.zip_path` (a local file path, default `"../../dist/lambda.zip"`) resolves to an existing local file — always wins, since it's an explicit "I have a build I'm actively testing" signal; (2) `zip_path` does not resolve to an existing file, and `lambda_source.github_release_version` (a git tag string, default `null`) is non-null — the module downloads that tag's `lambda.zip` GitHub Release asset from `lambda_source.github_release_repo` (an `"owner/repo"` string, defaulting to this repo's own canonical location but overridable — GUD-001/PAT-001 already establish that forks are an expected, supported way to run this codebase, so this must not be hardcoded to one specific repo) and deploys it; (3) `zip_path` does not resolve AND `github_release_version` is `null` — fall back to whatever `source_code_hash` is already deployed (via a data source lookup), making `plan`/`apply` a silent no-op. `github_release_repo`, `github_release_version`, and `zip_path` are grouped into one `lambda_source` object variable (GUD-009) — `github_release_repo` has no effect without `github_release_version` being set, and `zip_path`/`github_release_version` are compared against each other on every apply to decide which tier is active. Tiers (1) and (2) MUST mirror their winning bytes to one fixed, machine-independent local path (rather than `aws_lambda_function` referencing `zip_path` or a per-version release path directly) — the AWS provider only re-reads and re-uploads code when `filename` or `source_code_hash` differs from state, so a stable, tier-independent `filename` value is what makes tier (3) an actual no-op requiring no file to exist. `lifecycle.ignore_changes` on `filename` is not a viable substitute for this: it would freeze `filename` to whatever value is currently recorded in state, permanently, regardless of which tier is active — blocking every real deploy (including tiers (1) and (2)) once that frozen value stops being a readable file, since the AWS provider still tries to re-read `filename` for any update to the resource, for any reason at all. Note tier (3)'s condition is not "neither field is set" — `zip_path` always holds some value (its own default or an override) whether or not a file actually exists there; it's the file's non-existence, not the field's absence, that matters. `github_release_version` MUST NOT attempt to auto-detect itself from the module call's own `source = "...?ref=<tag>"` — Terraform has no mechanism for a module to introspect its own source/ref meta-arguments. Keeping the two in sync is the consumer's responsibility, and it MUST be done as two independent literal values, not a single shared value — `source`'s ref is a true compile-time-only string (Terraform resolves a module's source address during `terraform init`, before any locals or variables are evaluated), so unlike every other input this module accepts, it cannot be interpolated from a `local` at all. A consumer who tries `source = "...?ref=${local.version}"` gets a hard "Variables not allowed" error.
- **GUD-009**: Related Terraform input variables MUST be grouped into a single object variable when they are only ever meaningful/used together. `lambda_source` bundles `github_release_repo`/`github_release_version`/`zip_path` (GUD-008) since all three feed the same three-tier precedence decision. `git_providers`/`notifiers` bundle per-instance credential and identity fields (`app_id`/`app_private_key`/`base_url`/`org_allowlist`/`token`/`username`/`webhook_secret` per provider entry; `bot_token`/`delivery_method`/`target`/`webhook_url` per notifier entry) into one wide object type per list, discriminated by `type` — each list entry is a tight, self-contained bundle for one instance, and a list (rather than a single object) is how the module expresses "zero or more simultaneous instances" (Section 4's multi-instance support) within Terraform's constraint of one uniform object schema per list. `username`/`org_allowlist` live inside `git_providers` rather than as separate top-level variables specifically so each provider instance's username/org-list is independently settable — a GitHub login/org-list and a Forgejo one can legitimately differ. The first entry's `username` is unwrapped via `nonsensitive()` in `locals.tf` since it's also load-bearing in `owner`'s default (GUD-006), itself used in the non-sensitive `Description`/`Owner` tags — without that unwrap, deriving that non-sensitive value from something inside a `sensitive = true` object would be a hard Terraform error, not just a plan-output redaction. `resource_name_suffix` (GUD-006) has no such dependency, since it's never derived from `git_providers` at all. Both `git_providers` and `notifiers` MUST be declared `sensitive = true` as a whole, since `app_private_key`/`webhook_secret`/`token`/`bot_token`/`webhook_url` are real secrets and Terraform cannot mark sensitivity per-attribute within a single object-typed variable — this also hides non-sensitive sibling attributes (`app_id`, `delivery_method`, `name`, `org_allowlist`, `target`, `type`, `username`) from plan output by default, an accepted tradeoff in favor of never risking a secret leaking into plan/apply output (aside from the one `nonsensitive()` carve-out above). `lambda_source` has no such tradeoff to make, since none of its fields are sensitive.
- **PAT-001**: Duplicating or copying Terraform configuration between repositories (rather than referencing a single versioned module) is explicitly disallowed — it causes drift and violates the single-canonical-source convention a mature Terraform repo should already have.
- **CON-005**: Deployment into an employer's Terraform repository MUST follow that repository's existing safety process in full (e.g., mandated review tooling, atomic single-state PRs, human-run-only `apply`/`destroy`) — the specific process is whatever that repository already requires; this spec doesn't prescribe one.

## 4. Interfaces & Data Contracts

### Inbound: GitHub Webhook → Lambda Function URL

Delivered by the GitHub App installation. Relevant event types and the fields the handler depends on:

| Event | Trigger condition consumed | Key fields used |
|---|---|---|
| `issue_comment` | `action == "created"`, `issue.pull_request` present | `issue.pull_request.url`, `issue.draft` (requires a follow-up PR fetch), `comment.user.login`, `repository.full_name` |
| `pull_request_review_comment` | `action == "created"` | `pull_request.draft` (already present, no fetch needed), `comment.user.login`, `comment.body`. Covers both a thread's first inline comment and any replies within it — GitHub delivers both identically, with no field distinguishing a reply from a new thread. Requires the `pull_request_review_comment` webhook subscription (SEC-004) in addition to the events above; a missing subscription here produces no delivery at all, not a processing error. |
| `pull_request_review` | `action == "submitted"`, `review.state in {approved, changes_requested, commented}` (CON-001) | `pull_request.draft`, `review.state`, `review.user.login` |
| `pull_request` | `action == "closed"` and `pull_request.merged == true` | `pull_request.draft`, `pull_request.merged`, `pull_request.merged_by.login` |
| `pull_request` | `action == "labeled"` | `pull_request.draft`, `label.name` |
| `pull_request` | `action == "unlabeled"` | `pull_request.draft`, `label.name` |
| `pull_request` | `action == "synchronize"` | `pull_request.draft`, `sender.login`, `after` (new head commit SHA), `repository.html_url` (used to build the commit permalink: `{repository.html_url}/commit/{after}`) |
| `pull_request` | `action == "reopened"` | `pull_request.draft`; subscription determined by thread-store lookup (REQ-020), not the fields listed under Section 3's outbound REST calls |
| `pull_request` | `action == "closed"`, `pull_request.merged == false` | `pull_request.draft`; subscription determined by thread-store lookup (REQ-021), same as "reopened" |
| `pull_request` | `action == "edited"`, `changes.title` present | `pull_request.title`, `pull_request.html_url` (REQ-018 thread header refresh, not a notification) |

All handlers MUST discard the event early if `pull_request.draft == true` (or, for `issue_comment`, if the referenced PR is a draft — requires fetching the PR object since `issue_comment` payloads do not include `draft`).

### Inbound: Forgejo Webhook → Lambda Function URL

Delivered by a repository-, organization-, or system-level Forgejo webhook (SEC-005) — identified via `X-Forgejo-Event`/`X-Forgejo-Signature` headers, which a real Forgejo delivery sends alongside GitHub/Gitea/Gogs-compatible header names for drop-in tool compatibility (see Section 4's multi-instance subsection and SEC-002). Relevant event types and the fields the handler depends on (per `internal/provider/forgejo/provider.go`):

| Event | Trigger condition consumed | Key fields used |
|---|---|---|
| `issue_comment` | `action == "created"`, `is_pull == true` | `pull_request` (embedded in the payload already — unlike GitHub, no follow-up fetch needed), `comment.user.login`, `comment.body`, `comment.html_url`, `repository` |
| `pull_request_approved` | (event type itself is the verdict — no separate action/state field to check) | `pull_request.draft`, `review.content` (body), `sender.login` — delivered as a review with Forgejo's resolved state `"approved"` |
| `pull_request_rejected` | same as above | same as above, resolved state `"changes_requested"` |
| `pull_request_comment` | same as above | same as above, resolved state `"commented"` |
| `pull_request` | `action == "opened"/"closed"/"reopened"/"edited"/"synchronized"/"label_updated"/"label_cleared"` | `pull_request.draft`, `pull_request.merged`; `action == "synchronized"` carries no head-commit-SHA field at all (confirmed against Forgejo's own server source) — the resulting notification renders without a commit permalink, unlike GitHub's equivalent; `action == "label_updated"/"label_cleared"` carry no label name or add/remove direction at all (also confirmed against Forgejo's own server source) — notified with generic "updated the PR's labels" text rather than GitHub's specific "added/removed the 'X' label" wording |

Forgejo's `"synchronized"` action is translated to GitHub's canonical `"synchronize"` spelling before reaching `internal/handler`, so the handler's action-based routing needs no provider-specific branching (Section 4's multi-instance subsection).

**Known gap (FUT-003)**: Forgejo has no equivalent to GitHub's `pull_request_review_comment` event — inline/diff-specific review comments are not notified for a Forgejo-watched repo, only general issue/PR comments and whole-review verdicts.

### Outbound: GitHub REST API (via Installation Access Token)

Used to compute subscription state (REQ-001) at event time:

| Purpose | Endpoint (REST) |
|---|---|
| List PR commits (check commit authorship) | `GET /repos/{owner}/{repo}/pulls/{pr}/commits` |
| List PR reviews | `GET /repos/{owner}/{repo}/pulls/{pr}/reviews` |
| List PR issue comments | `GET /repos/{owner}/{repo}/issues/{pr}/comments` |
| List PR review comments | `GET /repos/{owner}/{repo}/pulls/{pr}/comments` |
| Fetch PR (for draft status / author) | `GET /repos/{owner}/{repo}/pulls/{pr}` |

### Outbound: Forgejo REST API (via Personal Access Token)

Used identically to the GitHub table above — same purposes, same REQ-001 subscription computation, against `internal/provider.Client`'s same interface. Endpoints per the `forgejo-sdk` dependency (Section 8):

| Purpose | Endpoint (REST) |
|---|---|
| List PR commits (check commit authorship) | `GET /repos/{owner}/{repo}/pulls/{pr}/commits` |
| List PR reviews | `GET /repos/{owner}/{repo}/pulls/{pr}/reviews` |
| List PR issue comments | `GET /repos/{owner}/{repo}/issues/{pr}/comments` (no pagination support on this one endpoint — Forgejo's API exposes only a since/before time filter here, always a single request) |
| List PR review comments | No flat equivalent to GitHub's single endpoint — lists every review on the PR (`GET /repos/{owner}/{repo}/pulls/{pr}/reviews`), then fetches each review's own comments individually (`GET /repos/{owner}/{repo}/pulls/{pr}/reviews/{review_id}/comments`) and flattens the results; an N+1 request cost (N = review count) accepted for this notifier's low-volume, per-event usage. |
| Fetch PR (for draft status / author) | `GET /repos/{owner}/{repo}/pulls/{pr}` |

### Outbound: Slack

- **REQ-013**: The system MUST support both Slack delivery mechanisms, selectable via configuration, not a single hardcoded choice:
  - **Bot token** (`chat.postMessage`) — required for threading (REQ-015) and for DM delivery.
  - **Incoming webhook URL** — required when the user prefers routing to a channel without managing a Slack App/bot, at the cost of no threading (REQ-017).
- **REQ-014**: Exactly one delivery mechanism MUST be configured per deployment (mutually exclusive, not both simultaneously) — whichever secret/config is present (bot token vs. webhook URL) determines which delivery path the Lambda uses.
- **REQ-015**: With bot-token delivery, all notifications for the same PR (identified by owner/repo/number) MUST be grouped into a single Slack thread. The first notification-worthy event for a PR MUST create the thread by posting a generic header — `owner/repo#number (@author): title` — and every notification for that PR, including that first one, MUST be posted as a plain reply (`@sender action`) under that header. In the header, the portion up to and including the colon (`owner/repo#number (@author):`) MUST be rendered in Slack mrkdwn bold (`*...*`), with the title after it unstyled. In each reply, only the `@sender` mention MUST be bold; the action verb and any freeform detail (comment/review body preview) after it MUST stay unstyled.
- **REQ-016**: Thread state (PR → Slack header message timestamp) MUST be persisted externally to the Lambda (not in-memory), since Lambda execution environments don't reliably persist state between invocations. This does not conflict with REQ-004's "no persistent subscription database" — that requirement is about subscription determination, which is unrelated bookkeeping.
- **REQ-017**: Threading (REQ-015) is only possible with bot-token delivery, since only `chat.postMessage` returns a message timestamp to reply against — Slack incoming webhooks never return one. Incoming-webhook delivery MUST instead post one flat message per notification, containing the same header line as the first line and the event as a Slack blockquote (`> @sender action`) on the line beneath it, with the same bold formatting as REQ-015, e.g. (rendered in Slack):
  ```
  *my-org/my-repo#1299 (@emmahsax):* Add widget support
  > *@reviewer1* commented: Looks good to me
  ```
- **REQ-018**: When a PR's title changes (a GitHub `pull_request` webhook with `action: "edited"` and a `changes.title` key — GitHub omits keys in `changes` for anything that didn't change, so this is how a title-specific edit is distinguished from other edits like a base-branch change), and a Slack thread already exists for that PR (bot-token delivery only — see REQ-015/REQ-017), the system MUST update that thread's header message in place (via Slack's `chat.update`) to reflect the new title. This requires no subscription check and sends no new message — only the existing header's text changes. If no thread exists yet for that PR, or delivery is incoming-webhook, this MUST be a silent no-op — with incoming-webhook delivery specifically, this means previously sent messages are NEVER retroactively rewritten; each REQ-017 flat message reflects only the title at the moment that specific message was sent, and a later title change only affects the next message sent, not any already-delivered ones.

### Internal Architecture: Provider / Notifier Abstraction

No requirements changed by this section — it documents an internal restructuring, not new behavior. Same webhook payloads in, same notification text out.

The codebase is split behind two Go interfaces so a second git-hosting platform or chat destination can be added without touching the notification-rule logic in `internal/handler`:

- **`internal/provider.Provider`** (`internal/provider/provider.go`) — the git-hosting platform side: `WebhookMeta` (extracts the event-type/signature values from whatever header names a provider's webhook delivery uses), `VerifyWebhook`, `ParseEvent` (decodes a provider's raw webhook body into the normalized `provider.Event`), and `Client` (builds an authenticated API client scoped to an opaque, provider-defined `AuthRef` — a GitHub App installation ID; unused for Forgejo, which authenticates with a plain personal access token with no per-event exchange). `internal/provider.Client` is the minimal PR-data API surface (`PullRequest`, `PullRequestCommits`, `PullRequestReviews`, `IssueComments`, `ReviewComments`) the subscription rule and handler need, regardless of which git host is behind it. `internal/provider.IsSubscribed` (REQ-001's rule) is implemented once, against this interface, so it runs unchanged for every provider. `internal/provider/github` was a straight move of the previous `internal/githubapp` package, plus the webhook-payload-to-`Event` mapping that previously lived inline in `internal/handler`. `internal/provider/forgejo` is the second implementation, built on the community `forgejo-sdk` rather than hand-rolled HTTP.
- **`internal/notifier.Notifier`** — the chat-destination side: `Send(ctx, text, threadTS) (Result, error)` and `Update(ctx, ts, text) error`, both already opaque-string in/out (no Slack-specific types in the interface). `internal/notifier/slack` is the only implementation today.

**Formatting leak fixed**: `internal/handler` previously hardcoded Slack mrkdwn syntax (`*bold*`, `<url|text>` links, `\n> ` blockquote) directly in `buildHeader`/`notify` — the leak this section used to flag as deliberately unfixed. `internal/notifier.Notifier` gained three formatting methods — `FormatHeader`, `FormatAction`, `FormatFlatMessage` — so each notifier implementation renders in its own destination's markup; `internal/handler` now only ever passes plain content through these methods and sends back whatever string comes out, never constructing marked-up text itself. Built as a notifier-side formatting *hook* (methods on the interface), not a markdown-flavor parameter, since a hook lets each implementation decide its own rendering with no shared assumption about markup syntax across destinations — still not validated against a second concrete `Notifier` implementation, since none exists yet, but no longer blocks one from being added.

#### Multi-instance: watching several providers and notifiers at once

No requirements changed by this subsection either — REQ-001/REQ-005/etc.'s rules are unchanged, just now evaluated once per configured provider instance. This is distinct from FUT-002 (multi-*user*, i.e. notifying several different humans): this is one user watching several of their own accounts/instances/destinations at once (e.g. a personal GitHub.com account and a self-hosted Forgejo instance, or two separate Slack channels) — REQ-010's single-user constraint is unchanged.

- **`config.Config`** no longer holds a single active provider/notifier — it holds `Providers []ProviderInstance` and `Notifiers []NotifierInstance` (always ≥1 entry after `Load()`), each a `{Name, Type, <type-specific config>}` tuple. `Name` is a free-form identifier (defaults to `Type` when unset) used only to namespace thread-store keys — never parsed. `github.Config` gained an optional `BaseURL` (empty means api.github.com) so a GitHub Enterprise Server / self-hosted instance is just another configured instance, not a special case — **untested against a real GHES deployment**, written from GitHub's documented API base path convention, not verified live.
- **Two independently-selected loading schemes**, for providers and notifiers separately: the legacy single-instance env vars (`PROVIDER_TYPE` + flat `GITHUB_*`/`FORGEJO_*`; `NOTIFIER_TYPE` + flat `SLACK_*`) are unchanged and remain fully valid — no currently-deployed single-instance Lambda needs any change. Setting `PROVIDER_COUNT`/`NOTIFIER_COUNT` (a positive integer) opts into an indexed multi-instance scheme instead (`PROVIDER_<i>_NAME`/`TYPE`/..., 1-based, read in place of — not merged with — the legacy vars). A malformed count (set but not a positive integer) is a hard config error, not a silent fallback.
- **`internal/handler.Handler`** holds `providers []providerInstance`/`notifiers []notifierInstance` instead of one of each. `WebhookMeta` tries each configured provider instance's own header-extraction *and* that same instance's `VerifyWebhook` together, falling through to the next instance unless both succeed — **not** simply the first instance whose header names are present, which was the original (incorrect) design: a real Forgejo delivery also carries `X-GitHub-Event`/`X-Hub-Signature-256` (and `X-Gitea-*`/`X-Gogs-*`) headers alongside its own `X-Forgejo-*` ones, for drop-in compatibility with tools expecting those formats, so "distinct provider types use disjoint header names" does not hold in practice — confirmed against a live Forgejo instance, not a hypothetical. With a GitHub instance configured first, the original header-names-only extraction matched GitHub's format for what was actually a Forgejo delivery, handing a GitHub-formatted signature string to verification that could never succeed against either secret. `Handle` identifies *which* instance a delivery belongs to the same way, trying each instance's `VerifyWebhook` until one succeeds — the same mechanism as authentication, since each instance's secret is independent. `notify` fans a single event out to every configured notifier instance; if one instance's `Send` fails while others succeed, the whole call still returns an error (triggering the provider's webhook retry) rather than swallowing the partial failure, accepting that an already-successful instance may receive a duplicate message on retry.
- **`threadstore.Key`** gained `providerName`/`notifierName` parameters, prefixing the existing `owner/repo#number` format — without this, a GitHub repo and a Forgejo repo sharing an `owner/repo` name would collide on thread state, and (now that fan-out exists) the same PR's thread in notifier A would collide with its thread in notifier B. This is a one-time, cosmetic deploy consequence for any existing in-flight PR thread: old DynamoDB rows simply stop matching the new key format (and age out via the table's existing TTL) — a PR with ongoing activity at the moment this deploys gets a fresh thread header posted once, not continued history, but no data is lost.
Terraform wiring for this is built (see Configuration Contract below) — `git_providers`/`notifiers` are lists from the start, each entry generating one indexed `PROVIDER_<i>_*`/`NOTIFIER_<i>_*` env-var group. There is no separate single-instance Terraform variable shape; a one-element list is simply the common case. (Earlier design-doc drafts floated an additive single-instance-plus-indexed-scheme Terraform split — superseded before merging, since collapsing to one mechanism from the start avoids maintaining two Terraform-level shapes indefinitely for marginal ergonomic benefit.)

### Configuration Contract (Terraform module inputs — as implemented)

```hcl
variable "git_providers" {
  description = "Every git-hosting platform instance this deployment watches, simultaneously (≥1 required). One wide object type covers both github/forgejo entries, discriminated by type, with per-type required-field validation."
  sensitive   = true
  type = list(object({
    app_id          = optional(string, "")
    app_private_key = optional(string, "")
    base_url        = optional(string, "") # optional for github (Enterprise Server); required for forgejo
    name            = optional(string, "")
    org_allowlist   = optional(list(string), [])
    token           = optional(string, "") # forgejo only
    type            = string # "github" | "forgejo"
    username        = optional(string, "")
    webhook_secret  = optional(string, "")
  }))
}

variable "notifiers" {
  description = "Every chat destination this deployment fans a notification out to, simultaneously (≥1 required)."
  sensitive   = true
  type = list(object({
    bot_token       = optional(string, "")
    delivery_method = optional(string, "") # "bot_token" | "incoming_webhook"
    name            = optional(string, "")
    target          = optional(string, "")
    type            = string # "slack" (only implementation today)
    webhook_url     = optional(string, "")
  }))
}
```

Per GUD-005, secret values (`app_private_key`/`webhook_secret`/`token` per `git_providers` entry, `bot_token`/`webhook_url` per `notifiers` entry) are passed as direct sensitive Terraform variables — the module does not read them from SSM or any other backend itself. A consumer resolves them however its own Terraform setup manages secrets before passing the value in.

**Note on the variable name**: the provider-list variable is named `git_providers`, not `providers` — Terraform reserves `providers = {...}` as a module-call meta-argument for passing aliased provider configurations into a child module, so a regular input variable named `providers` would collide with that reserved syntax at the call site.

## 5. Acceptance Criteria

- **AC-001**: Given a non-draft PR the user authored, When a new comment is posted on it by someone else, Then the user receives a Slack notification.
- **AC-002**: Given a non-draft PR the user has never authored, committed to, reviewed, or commented on, When someone requests the user for review, Then no Slack notification is sent.
- **AC-003**: Given a non-draft PR the user has never authored, committed to, reviewed, or commented on, When someone @mentions the user in a comment, Then no Slack notification is sent.
- **AC-004**: Given a PR the user previously reviewed, When the PR is later merged, Then the user receives a Slack notification, regardless of who merged it.
- **AC-005**: Given a draft PR the user authored, When a comment is posted on it, Then no Slack notification is sent.
- **AC-006**: Given a PR the user authored that is converted from draft to ready-for-review, When a label is subsequently added, Then the user receives a Slack notification (draft status is evaluated at the time of the labeling event, not at PR creation).
- **AC-007**: Given a PR in an organization not in the provider instance's `org_allowlist`, When a webhook event for it reaches the Lambda, Then the event is rejected by the `org_allowlist` check and no Slack notification is sent. Distinct from an organization the provider isn't installed on/webhooked to at all, where no event reaches the Lambda in the first place — both end in no notification, but for different reasons at different points in the pipeline.
- **AC-008**: Given the GitHub App is suspended or uninstalled, When any PR activity occurs, Then no webhook is delivered and no notification is sent (kill-switch verification).
- **AC-009**: Given a webhook request without a valid `X-Hub-Signature-256` matching the configured secret, When it is received by the Lambda Function URL, Then the request is rejected and no GitHub API calls are made.
- **AC-010**: Given a non-draft PR the user authored, When the PR is merged, Then the user receives a Slack notification, regardless of who merged it and regardless of whether the user also reviewed, committed, or commented.
- **AC-011**: Given a PR the user is subscribed to (e.g., they authored or reviewed it) that has already been merged, When a new comment is posted on it afterward, Then the user receives a Slack notification (subscription and non-draft status persist past merge).
- **AC-012**: Given bot-token delivery and a PR with no existing thread, When the first notification-worthy event for that PR arrives, Then a generic header message is posted first (no `thread_ts`), followed by the event itself as a plain reply threaded under that header — the header text does not vary based on which event triggered it.
- **AC-013**: Given bot-token delivery and a PR with an existing thread, When a second notification-worthy event for that same PR arrives, Then no new header is posted — only a plain reply threaded under the existing header.
- **AC-014**: Given incoming-webhook delivery, When any notification-worthy event arrives, Then exactly one flat message is sent containing the header line followed by the event as a blockquoted (`> `) line, with no separate header message ever sent.
- **AC-015**: Given bot-token delivery and a PR with an existing thread, When the PR's title is edited, Then the thread's header message is updated in place via `chat.update` and no new message is sent to the channel.
- **AC-016**: Given a PR with no existing thread (regardless of delivery method), When the PR's title is edited, Then nothing is sent to Slack at all — no error, no message.
- **AC-017**: Given a PR is edited but the title itself did not change (e.g., only the base branch changed), When the webhook arrives, Then no header update and no notification occurs.
- **AC-018**: Given a non-draft PR the user is subscribed to, When someone else posts an inline diff comment (`pull_request_review_comment`, `action: "created"`) — whether it's the first comment in a new review thread or a reply within an existing one — Then the user receives a Slack notification, formatted identically to an `issue_comment` notification.
- **AC-019**: Given a non-draft PR the user is subscribed to, When someone else submits a review with state `"commented"` (CON-001), Then the user receives a Slack notification formatted the same way as a plain comment (`@sender commented: <body preview>`), not a distinct "approved"/"changes requested" wording and not silently ignored.
- **AC-020**: Given a non-draft PR the user is subscribed to, When a label is removed from it, Then the user receives a Slack notification, symmetric with AC for label addition.
- **AC-021**: Given a non-draft PR the user is subscribed to, When someone else submits a review with state `"commented"` and an empty or whitespace-only body (CON-001), Then no Slack notification is sent.
- **AC-022**: Given a non-draft PR the user is subscribed to, When someone else submits a review with state `"approved"` or `"changes requested"` and an empty body, Then the user still receives a Slack notification — the empty-body exception in CON-001 applies only to the "commented" state.
- **AC-023**: Given a non-draft PR the user is subscribed to, When someone else pushes a new commit to it (`pull_request` `synchronize`), Then the user receives a Slack notification whose link points to that commit's GitHub HTML URL (`{repository.html_url}/commit/{after}`), not the PR itself.
- **AC-024**: Given a draft PR, When a commit is pushed to it, Then no Slack notification is sent (REQ-005/REQ-019).
- **AC-025**: Given a non-draft, subscribed PR, When the user themself pushes a commit to it, then the user still receives a Slack notification, regardless of whether the user authored the PR (REQ-022 — superseded: earlier versions of this spec suppressed this case).
- **AC-026**: Given bot-token delivery, a non-draft PR, and an existing Slack thread for it, When the PR is reopened, Then the user receives a Slack notification, regardless of who reopened it.
- **AC-027**: Given bot-token delivery and a PR with no existing Slack thread, When the PR is reopened, Then no Slack notification is sent (the user was never subscribed, and reopening alone doesn't create a subscription).
- **AC-028**: Given bot-token delivery and an existing Slack thread for a PR, When the PR is reopened directly into a draft state, Then no Slack notification is sent (REQ-005/REQ-020).
- **AC-029**: Given bot-token delivery, a non-draft PR, and an existing Slack thread for it, When the PR is closed without merging, Then the user receives a Slack notification, regardless of who closed it.
- **AC-030**: Given bot-token delivery and a PR with no existing Slack thread, When the PR is closed without merging, Then no Slack notification is sent.
- **AC-031**: Given bot-token delivery and an existing Slack thread for a PR, When the PR is merged (`closed` with `merged: true`), Then exactly one notification is sent (the merge notification per REQ-011/REQ-012) — REQ-021's close trigger MUST NOT also fire for the same event.
- **AC-032**: Given incoming-webhook delivery, When a PR is reopened or closed without merging, Then no Slack message is sent at all, regardless of thread-equivalent state, since incoming-webhook delivery has no thread store (CON-006).
- **AC-033**: Given a non-draft, subscribed PR, When the user themself submits a review with state "approved" or "changes requested", Then the user still receives a Slack notification (REQ-022).
- **AC-034**: Given a non-draft, subscribed PR, When the user themself submits a review with state "commented" and a non-empty body, Then the user still receives a Slack notification (REQ-022).
- **AC-035**: Given a non-draft, subscribed PR, When the user themself submits a review with state "commented" and an empty or whitespace-only body, Then no Slack notification is sent — CON-001's content-based suppression applies regardless of who the reviewer is (REQ-022 only removes the actor exclusion, not CON-001's).
- **AC-036**: Given a non-draft, subscribed PR, When the user themself posts a plain comment (issue comment) or an inline review comment on it, Then the user still receives a Slack notification with the same link/preview formatting as a comment from anyone else (REQ-022).

## 6. Test Automation Strategy

- **Test Levels**: Unit tests for the subscription-determination logic and event-filtering logic (pure functions, mockable GitHub API responses); integration test(s) against a real or sandboxed GitHub repository/App installation to validate end-to-end webhook delivery and Slack posting; no UI, so no end-to-end browser testing applies.
- **Frameworks**: Standard Go `testing` package with table-driven tests, plus `net/http/httptest` for fake GitHub API and Slack API servers — no additional test framework needed.
- **Test Data Management**: Use recorded/fixture GitHub webhook payloads (from GitHub's documented example payloads or captured from a personal test repo) rather than live org data.
- **CI/CD Integration**: Personal repo should run unit tests on push via GitHub Actions (free tier for personal repos).
- **Coverage Requirements**: No formal threshold mandated; prioritize coverage of the subscription rule (REQ-001–REQ-004) and draft-filtering (REQ-005) since these are the highest-risk-of-silent-bug areas.
- **Performance Testing**: Not applicable at this scale (single user, low PR volume).

## 7. Rationale & Context

- The previous tool providing this functionality is being canceled at the employer level; the user relies on it heavily and needs continuity.
- A **webhook-driven** design was chosen over a scheduled poller because GitHub webhook payloads directly identify the triggering action (comment/review/merge/label), avoiding the need to track "since last check" state and diff API responses — this is both simpler to implement and gives near-instant delivery instead of poll-interval latency.
- A **GitHub App owned by the user personally** (rather than a Personal Access Token, and rather than an App owned by the employer org) was chosen specifically so the kill-switch is independent of the user's org membership: if the user is offboarded, org access revocation alone does not require anyone to remember to also revoke this tool's access — the user can suspend the App themselves at any time, and a teammate can also uninstall it from the org's installed-GitHub-Apps settings without needing the user's cooperation.
- **A Forgejo provider instance's personal access token and webhook secret follow the same personal-ownership principle**, even though Forgejo has no GitHub-App-style installable identity to suspend: the token is generated under the user's own Forgejo account, not an org-owned credential, so it remains under the user's control regardless of continued employer access — "offboarded with no notice" affects access to the *employer's* systems, not the user's own personal account, which was never tied to employment in the first place. Once the employer's use of a given token/webhook is done (e.g. after offboarding), the recommended practice is to regenerate the token and rotate the webhook secret anyway, specifically because both values land in the employer's Terraform state/secrets backend in plaintext (GUD-005) — rotation invalidates whatever copies remain there, even though nothing in the design makes that copy exploitable on its own once the corresponding webhook(s) are deleted.
- **No persistent subscription database** was chosen to keep the system stateless and cheap — subscription state is cheap to compute on-demand per event (a handful of GitHub API calls scoped to one PR) and avoids operating a database for a single-user, low-volume tool.
- The **repo-split (personal repo for code/module, thin consumer block in the employer repo)** balances two competing needs: full portability/ownership (the user keeps the real logic in something they own forever) against team visibility (the employer repo's copy is where teammates already look for "what's running in this AWS account," and Terraform state/PR history there provides the audit trail needed for someone else to find and destroy the resource if the user cannot).
- The module is **secrets-backend-agnostic** (GUD-005) rather than reading directly from a specific backend like SSM, since different consumers may already have their own secrets-management convention — forcing one specific backend would mean some consumers need to create throwaway resources in that backend just to satisfy the module's interface, instead of passing an already-resolved value straight through.
- **Lambda Function URL over API Gateway** was selected purely to minimize baseline cost, consistent with CON-002.
- **No notification trigger excludes the user's own action (REQ-022)** — an earlier design (REQ-001's original self-notification exclusion) suppressed notification for a user's own comments and pushed commits, on the theory that content-authorship events are about *other people's* input on a PR you're subscribed to, so your own input shouldn't ping you. The user explicitly reversed this: they want a complete Slack activity record of a subscribed PR — comments, commits, approvals, requested-changes, label changes, merges — regardless of who performed the action, including themself, so the thread reads as a full history rather than an others-only feed.
- **arm64 (Graviton2) over amd64/x86_64** for the Lambda's architecture — arm64 is roughly 20% cheaper per GB-second than x86_64 for equivalent Lambda workloads, on top of AWS's claimed better price-performance, making it the cheaper choice for CON-002's cost-minimization goal.
- **`lambda_source.github_release_version` (module self-downloads its own release) over a CI pre-apply hook** (e.g. Spacelift/Terrateam/etc `before_plan` shelling out to `curl`) for getting code onto non-interactive runners: a hook lives entirely outside this repo's Terraform, in whatever pipeline-specific config format the consumer's CI platform uses, so it can't be versioned, tested, or discovered alongside the module itself, and its pinned release URL has no structural link to the module's own `source` ref — nothing stops the two from silently drifting apart. A hook also hides real code changes: bumping only the module's `source` ref, with no local build and no CI-staged zip, changes nothing about `source_code_hash` (Section 4's data-source fallback returns whatever's already deployed), so a CI plan can report "no changes" even though the Lambda's code did change. `lambda_source.github_release_version` avoids this by making the release itself a real, typed Terraform input living in the same module block as `source`, rather than a raw string buried in separate CI-platform config — this doesn't eliminate the need to manually keep `lambda_source.github_release_version` and `source`'s ref in sync (Terraform's `source` argument can't reference a variable at all, so no mechanism can fully automate this — see GUD-008), but same-block proximity makes drift far easier to notice than a hook living in an entirely different file and config format. The cost is adding `hashicorp/http`/`hashicorp/local` as provider dependencies and the state-size/plan-time cost noted in PLT-003.

## 8. Dependencies & External Integrations

### External Systems
- **EXT-001**: GitHub (github.com, or a self-hosted GitHub Enterprise Server instance via `base_url` — untested against a real GHES deployment) — one source of PR/review/comment/label/merge events, via a GitHub App installation and its REST API.
- **EXT-002**: Slack — notification delivery target, via either a bot token or an incoming webhook.
- **EXT-003**: Forgejo (a self-hosted instance, `base_url` required) — another source of the same category of events, via a personal access token, its REST API, and a repository-, organization-, or system-level webhook. Independently configurable alongside or instead of EXT-001 (Section 4's multi-instance support) — not a fallback or alternative to GitHub, a peer.

### Third-Party Services
- **SVC-001**: GitHub Apps platform — provides webhook delivery, installation access tokens, and independent suspend/uninstall control (no additional SLA required beyond GitHub's own).
- **SVC-002**: Forgejo's webhook + personal access token system — provides the same category of webhook delivery and API access as SVC-001, with no additional SLA beyond the self-hosted instance's own. Independent suspend/uninstall control takes a different shape than GitHub's App model: deleting the webhook and/or revoking the personal access token, rather than uninstalling an app installation — either one independently stops delivery (SEC-005).

### Infrastructure Dependencies
- **INF-001**: AWS Lambda — hosts the event handler; must support a Function URL.
- **INF-002**: A secrets backend of the consumer's choosing (e.g. AWS SSM Parameter Store `SecureString` parameters, or another Terraform-managed secret store) — resolves to the plaintext values the module's `git_providers`/`notifiers` secret fields expect (GUD-005). Not a dependency of the module itself.
- **INF-003**: Whatever existing Terraform tooling and state backend a consumer already uses — needed only for the thin consumer block, not for the module itself.
- **INF-004**: AWS DynamoDB (on-demand billing) — required only for bot-token delivery, to persist PR → Slack-thread-timestamp state across Lambda invocations (REQ-016). Not created at all for incoming-webhook delivery, which has no thread state to persist.

### Data Dependencies
- None beyond live responses fetched per-event from whichever provider's REST API is relevant; no data warehousing or batch data dependency exists.

### Technology Platform Dependencies
- **PLT-001**: AWS Lambda runtime — Go, compiled to a static `arm64` binary and run via the `provided.al2023` custom runtime (no first-class managed Go runtime exists).
- **PLT-002**: Terraform — the personal module should avoid provider-version pins tighter than necessary, to stay usable across different consumers' Terraform versions.
- **PLT-003**: `hashicorp/http` (>= 3.3.0, for binary-safe `response_body_base64`) and `hashicorp/local` (>= 2.0.0, for `local_file`'s `content_base64sha256`) — the module's only non-`aws` provider dependencies. `required_providers` is a static declaration Terraform resolves at `terraform init` time, independent of the `count` gating their actual usage (GUD-008) — every consumer downloads and locks both providers regardless of whether `lambda_source.github_release_version` is ever set, not just the ones who use it. The larger, genuinely conditional cost applies whenever tier (1) or tier (2) (GUD-008) is actually active — a real local build at `lambda_source.zip_path`, or `lambda_source.github_release_version` set — and splits into three distinct effects rather than one. First, whichever tier is active mirrors its zip's bytes into a `local_file` (GUD-008), growing Terraform state size by roughly the zip's size; on a workspace where that `local_file` persists between applies (e.g. a developer's own machine), an apply with unchanged content is a genuine no-op — state holds a current snapshot, not a history, so new bytes simply replace the stored value rather than adding a second copy alongside it. Second, that no-op assumption depends entirely on the mirrored file surviving between applies, which it does NOT on an ephemeral runner: Spacelift and most CI platforms start every run from a fresh checkout, and the mirrored file is gitignored, so on those platforms it's always missing at the start of a plan. `local_file`'s computed hash is unknown until the provider actually writes the file, so Terraform proposes — and performs — an update to `aws_lambda_function` on every single run in that environment, re-uploading identical bytes, regardless of whether the underlying content changed. This effect is specific to `lambda_source.github_release_version` in practice, since `zip_path` only takes effect when a real local build genuinely exists on disk, which normally isn't the case on the same ephemeral runners. Third, `lambda_source.github_release_version` specifically also costs a real network fetch on every single `plan`/`apply` where it's set, even when it hasn't changed, since Terraform data sources re-fetch on every plan rather than caching — this recurs independent of whether the second effect above ends up mattering. A local build via `lambda_source.zip_path` doesn't re-fetch anything (it's a plan-time file read, not a data source). A consumer with a versioned state backend (e.g. S3 bucket versioning) is a further exception where storage does genuinely accumulate across applies even in the non-ephemeral case, since each apply's full-state snapshot bakes in that zip-sized entry even though the live state file itself stays flat. Expect a `Warning: Response body is not recognized as UTF-8` on every `plan`/`apply` where `lambda_source.github_release_version` is set — harmless, not a correctness signal. `hashicorp/http` always populates its plain-string `response_body` attribute internally and warns when it isn't valid UTF-8 regardless of which attribute is actually read; this module only ever reads `response_body_base64` (binary-safe), so the warning doesn't reflect any problem with the downloaded content.
- **PLT-004**: `codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v4` (currently `v4.0.0`) — the Go dependency behind `internal/provider/forgejo`'s REST API client, a community SDK chosen over hand-rolling HTTP calls (unlike `internal/provider/github`, which is standard-library-only with no `go-github` dependency — an intentional asymmetry, not an inconsistency: GitHub's REST surface this project needs is small enough to hand-roll cheaply, while Forgejo's SDK was already available, actively maintained, and avoided re-deriving request/response shapes for a less-documented API from scratch).

### Compliance Dependencies
- None identified. This is a personal productivity tool operating only on the user's own PR activity metadata; it does not process other users' PII beyond GitHub/Forgejo usernames already visible in PR metadata.

## 9. Examples & Edge Cases

**Edge case — "committed but never commented"**: A user pushes a commit to a co-authored PR opened by someone else, then never comments or reviews it. Detecting this subscription case requires listing the PR's commits and checking each commit's author/committer identity against the user — already covered by the "List PR commits" API call in Section 4. This only becomes materially harder if the number of commits on a PR is large enough to require pagination, which is a straightforward implementation detail, not an architectural blocker.

**Edge case — draft PR converted to ready-for-review, then immediately labeled**: The `pull_request` `ready_for_review` action itself does not trigger a notification (REQ-007), but if a label is added afterward in a separate event, REQ-005/REQ-006 evaluate `draft` at that later event's time and correctly notify.

```json
// Example: pull_request_review webhook payload (trimmed) used to evaluate REQ-006
{
  "action": "submitted",
  "review": {
    "state": "changes_requested",
    "user": { "login": "someone-else" }
  },
  "pull_request": {
    "draft": false,
    "user": { "login": "emmahsax" },
    "number": 42
  },
  "repository": { "full_name": "my-org/example-repo" }
}
```

## 10. Validation Criteria

- All acceptance criteria in Section 5 pass against recorded/fixture webhook payloads.
- A manual end-to-end test: install the GitHub App on a personal test repository, open a PR, comment/review/label/merge it, and confirm Slack delivery matches Section 3's rules exactly, including negative cases (draft PRs, mention-only, review-request-only). **Done** — confirmed working against a real GitHub App/repo.
- The same manual end-to-end test, repeated against a real Forgejo instance (webhook + personal access token, across multiple organizations). **Done** — confirmed working, and this testing is specifically what surfaced and led to fixing the webhook header-disambiguation bug (Section 4's multi-instance subsection, SEC-002): a real Forgejo delivery's cross-vendor-compatible headers caused a GitHub-configured-first instance to extract the wrong provider's header format. Not caught by unit tests against fixture payloads alone, since those never model the real HTTP header set a live delivery carries — a concrete argument for keeping this live-instance validation step rather than treating recorded fixtures as sufficient on their own.
- Suspending or uninstalling the GitHub App immediately stops all notification delivery (AC-008), verified manually before relying on it as a real kill-switch. For a Forgejo instance, the equivalent is deleting its webhook(s) and/or revoking its personal access token (SEC-005) — same verification approach.
- The Terraform consumer block in an employer's repository plans/applies cleanly through that repository's normal review process, with no changes required inside the personal module itself.

## 11. Related Specifications / Further Reading

- GitHub Apps documentation: webhook event types, JWT-to-installation-token exchange flow — consult GitHub's own developer docs directly.
- Forgejo's own documentation: webhook event types and payload shapes, personal access token scopes — consult the specific self-hosted instance's documentation/version directly, since webhook UI labels and available event granularity are confirmed to vary by version (Section 4, SEC-005).

## 12. Future Improvements (Not Implemented)

Known gaps, deliberately deferred rather than built into v1. Each includes why it was deferred, so a future implementer can judge whether the tradeoff still holds.

- **FUT-001: Renewal / dead-man's-switch mechanism.** The kill-switch design (SEC-001, SEC-003) assumes *someone* — the user themself, or a remaining org admin — knows to go uninstall the GitHub App or destroy the Terraform-managed resources. If the user is offboarded without notice and nobody else is aware this tool exists, webhook processing and Slack notifications could continue indefinitely with no one prompted to check. A renewal mechanism would require the deploying user to periodically confirm they're still around (e.g., a scheduled reminder they must acknowledge, or a small CLI/script that bumps a "last renewed" timestamp in a datastore); a scheduled check (e.g. daily EventBridge-triggered Lambda) would compare that timestamp against a threshold (e.g. 30–45 days) and, if exceeded, either alert a shared channel or automatically disable notification delivery. **Deferred because**: the tool's blast radius is low (read-only GitHub access, Slack-only output, negligible AWS cost — an unnoticed instance is a hygiene issue, not a security incident), and the immediate mitigation adopted instead was informing a teammate/manager of the tool's existence and teardown steps out-of-band, so the auto-generated resource tags (GUD-004) have at least one other person primed to act on them. Worth revisiting if this pattern is reused for a tool with a larger blast radius.
- **FUT-002: Multi-user support.** Currently single-user (REQ-010) — notifies exactly one person per deployment, even though multiple `git_providers` entries can already be configured. Per-user *subscription detection* already works today as a side effect of multi-instance support (Section 4): each `git_providers` entry has its own `username`, and `IsSubscribed` evaluates that instance's own username independently, so two entries with two different usernames would already correctly detect each person's own subscriptions. The actual missing piece is *notification routing*: `notify` fans a matched event out to every configured `notifiers` entry unconditionally, with no mapping from "which provider instance matched" to "which notifier instance(s) should receive this" — so two different people sharing one deployment would see each other's notifications in the same Slack destination(s), not routed separately, unless they're fine sharing one feed. `owner`/`resource_name_suffix` (GUD-006) are also both singular per deployment, but that's cosmetic (AWS tags/resource naming only) — not a functional blocker. Supporting genuine multi-user notification delivery would require adding a provider-instance-to-notifier-instance mapping to `notify`, at minimum.
- **FUT-003: Forgejo inline/diff review comments are not notified.** `provider.KindPullRequestReviewComment` (AC-018/AC-036's "inline review comment" trigger) is only ever produced by the GitHub provider — `internal/provider/forgejo` never emits it; Forgejo's `issue_comment` wire event covers plain issue comments and general PR comments only in this codebase's handling today. Confirmed via code inspection and live testing against a real Forgejo instance, not a hypothetical gap. **Deferred because**: no concrete need identified yet, consistent with this project's standing preference against speculative feature-building — revisit if inline-diff-comment notifications turn out to matter in practice for a Forgejo-watched repo.
