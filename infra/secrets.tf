# Secrets the tasks read at start-up. ECS injects them as environment
# variables, so the code reads them exactly as in docker compose.
#
# Terraform creates every secret, but fills in only the RabbitMQ password and
# URL, which it generated itself. You put in the other three by hand (README "Plan",
# step 2.4), so their values never pass through Terraform or git:
#
#   aws secretsmanager put-secret-value --secret-id swellwatch/telegram-bot-token --secret-string '...'

locals {
  manual_secrets = {
    telegram_bot_token   = "swellwatch/telegram-bot-token"   # from @BotFather
    google_client_secret = "swellwatch/google-client-secret" # the Google OAuth client's secret
    mongo_uri            = "swellwatch/mongo-uri"            # Atlas: mongodb+srv://user:password@swellwatch.vdtsaok.mongodb.net/?...
  }
}

resource "aws_secretsmanager_secret" "manual" {
  for_each = local.manual_secrets
  name     = each.value
  # Delete at once on destroy, so a later apply can reuse the names.
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret" "rabbitmq_url" {
  name                    = "swellwatch/rabbitmq-url"
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret_version" "rabbitmq_url" {
  secret_id     = aws_secretsmanager_secret.rabbitmq_url.id
  secret_string = local.rabbitmq_url
}
