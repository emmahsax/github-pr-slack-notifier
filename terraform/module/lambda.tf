resource "aws_lambda_function" "this" {
  architectures = ["arm64"]
  description   = local.tags["Description"]

  environment {
    # Every provider/notifier instance is expressed as an indexed env var
    # group (PROVIDER_<i>_*/NOTIFIER_<i>_*, 1-based) — internal/config.Load's
    # indexed scheme, which the Go side already supports equally well for a
    # single entry as for many. See variables.tf's git_providers/notifiers
    # for the per-type field meanings.
    variables = merge(
      {
        PROVIDER_COUNT          = tostring(length(var.git_providers))
        NOTIFIER_COUNT          = tostring(length(var.notifiers))
        THREAD_STORE_TABLE_NAME = local.needs_thread_store ? aws_dynamodb_table.this[0].name : ""
      },
      merge([
        for idx, p in var.git_providers : {
          "PROVIDER_${idx + 1}_NAME"            = p.name
          "PROVIDER_${idx + 1}_TYPE"            = p.type
          "PROVIDER_${idx + 1}_APP_ID"          = p.app_id
          "PROVIDER_${idx + 1}_APP_PRIVATE_KEY" = p.app_private_key
          "PROVIDER_${idx + 1}_BASE_URL"        = p.base_url
          "PROVIDER_${idx + 1}_USERNAME"        = p.username
          "PROVIDER_${idx + 1}_ORG_ALLOWLIST"   = join(",", p.org_allowlist)
          "PROVIDER_${idx + 1}_WEBHOOK_SECRET"  = p.webhook_secret
          "PROVIDER_${idx + 1}_TOKEN"           = p.token
        }
      ]...),
      merge([
        for idx, n in var.notifiers : {
          "NOTIFIER_${idx + 1}_NAME"            = n.name
          "NOTIFIER_${idx + 1}_TYPE"            = n.type
          "NOTIFIER_${idx + 1}_DELIVERY_METHOD" = n.delivery_method
          "NOTIFIER_${idx + 1}_BOT_TOKEN"       = n.bot_token
          "NOTIFIER_${idx + 1}_TARGET"          = n.target
          "NOTIFIER_${idx + 1}_WEBHOOK_URL"     = n.webhook_url
        }
      ]...),
    )
  }

  filename         = local.effective_lambda_filename
  function_name    = local.lambda_function_name
  handler          = "bootstrap"
  memory_size      = 128
  role             = aws_iam_role.this.arn
  runtime          = "provided.al2023"
  source_code_hash = local.lambda_source_code_hash
  timeout          = 30

  tags = merge(
    local.tags,
    {
      Name         = local.lambda_function_name
      ResourceType = "LambdaFunction"
    }
  )
}

resource "aws_lambda_function_url" "this" {
  authorization_type = "NONE"
  function_name      = aws_lambda_function.this.function_name
}
