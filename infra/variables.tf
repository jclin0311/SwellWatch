variable "region" {
  description = "AWS region. This account's policy allows only us-east-2."
  type        = string
  default     = "us-east-2"
}

variable "github_repo" {
  description = <<-EOT
    The GitHub repository whose main branch may deploy, as GitHub names it in
    its OIDC tokens: owner@owner_id/name@repo_id. The ids pin the exact account
    and repository, so a new repository that reuses the name after a rename or
    deletion cannot deploy. Find them in CloudTrail's AssumeRoleWithWebIdentity
    events, or with: gh api repos/OWNER/NAME --jq '"\(.owner.id) \(.id)"'
  EOT
  type        = string
  default     = "jclin0311@199393166/SwellWatch@1487949217"
}

variable "google_client_id" {
  description = "Client id of the Google OAuth client (not secret). The secret goes in Secrets Manager."
  type        = string
}

variable "allowed_emails" {
  description = "Comma-separated Google accounts allowed to sign in. Empty (the default) lets any Google account in."
  type        = string
  default     = ""
}
