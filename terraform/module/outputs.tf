output "function_name" {
  description = "Name of the deployed Lambda function."
  value       = aws_lambda_function.this.function_name
}

output "function_url" {
  description = "Public HTTPS endpoint (auth type NONE — security is enforced inside the Lambda via webhook signature verification, per SEC-002, since neither GitHub nor Forgejo can do AWS SigV4). All configured git_providers entries share this one Function URL — configure it as the webhook URL on each one (each GitHub App's webhook settings, each Forgejo instance's repo/org webhook settings); the Lambda disambiguates an incoming delivery by which configured instance's signature verifies."
  value       = aws_lambda_function_url.this.function_url
}

output "role_arn" {
  description = "IAM role ARN assumed by the Lambda function."
  value       = aws_iam_role.this.arn
}

output "thread_store_table_name" {
  description = "DynamoDB table grouping a PR's notifications into Slack threads. Empty string when no configured notifiers entry uses bot_token delivery, which can't thread."
  value       = local.needs_thread_store ? aws_dynamodb_table.this[0].name : ""
}
