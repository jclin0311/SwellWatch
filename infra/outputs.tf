output "site_url" {
  description = "The site. Open it once the first deploy has run."
  value       = local.site_url
}

output "google_redirect_uri" {
  description = "Add this to the Google OAuth client's authorized redirect URIs."
  value       = "${local.site_url}/api/auth/google/callback"
}

# For the GitHub Actions repository variables (Settings > Secrets and variables > Actions > Variables).
output "github_variables" {
  value = {
    AWS_REGION                 = var.region
    AWS_ROLE_ARN               = aws_iam_role.deploy.arn
    ECR_REGISTRY               = split("/", aws_ecr_repository.svc["surfalert"].repository_url)[0]
    ECS_CLUSTER                = aws_ecs_cluster.main.name
    WEB_BUCKET                 = aws_s3_bucket.web.bucket
    CLOUDFRONT_DISTRIBUTION_ID = aws_cloudfront_distribution.site.id
  }
}

output "secrets_to_fill" {
  description = "Put a value in each with: aws secretsmanager put-secret-value --secret-id <name> --secret-string '...'"
  value       = values(local.manual_secrets)
}
