resource "aws_lambda_function" "this" {
  architectures = ["arm64"]
  description   = local.tags["Description"]

  environment {
    variables = {
      FORGEJO_BASE_URL        = var.provider_type == "forgejo" ? var.forgejo.base_url : ""
      FORGEJO_ORG_ALLOWLIST   = var.provider_type == "forgejo" ? join(",", var.forgejo.org_allowlist) : ""
      FORGEJO_TOKEN           = var.provider_type == "forgejo" ? var.forgejo.token : ""
      FORGEJO_USERNAME        = var.provider_type == "forgejo" ? var.forgejo.username : ""
      FORGEJO_WEBHOOK_SECRET  = var.provider_type == "forgejo" ? var.forgejo.webhook_secret : ""
      GITHUB_APP_ID           = var.provider_type == "github" ? var.github.app_id : ""
      GITHUB_APP_PRIVATE_KEY  = var.provider_type == "github" ? var.github.app_private_key : ""
      GITHUB_ORG_ALLOWLIST    = var.provider_type == "github" ? join(",", var.github.org_allowlist) : ""
      GITHUB_USERNAME         = var.provider_type == "github" ? var.github.username : ""
      GITHUB_WEBHOOK_SECRET   = var.provider_type == "github" ? var.github.webhook_secret : ""
      PROVIDER_TYPE           = var.provider_type
      SLACK_BOT_TOKEN         = var.slack.delivery_method == "bot_token" ? var.slack.credential : ""
      SLACK_DELIVERY_METHOD   = var.slack.delivery_method
      SLACK_TARGET            = var.slack.target
      SLACK_WEBHOOK_URL       = var.slack.delivery_method == "incoming_webhook" ? var.slack.credential : ""
      THREAD_STORE_TABLE_NAME = var.slack.delivery_method == "bot_token" ? aws_dynamodb_table.this[0].name : ""
    }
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
