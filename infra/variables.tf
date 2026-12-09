variable "region" {
  description = "AWS region. This account's policy allows only us-east-2."
  type        = string
  default     = "us-east-2"
}

variable "github_repo" {
  description = "owner/name of the GitHub repository whose main branch may deploy."
  type        = string
  default     = "jclin0311/SwellWatch"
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
