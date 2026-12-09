# SwellWatch on AWS: CloudFront in front of an S3 bucket (the page) and an
# internal ALB (the API), ECS Fargate for the two services and RabbitMQ.
# MongoDB is Atlas, outside AWS. See README "Plan".
#
#   terraform init
#   terraform plan
#   terraform apply
#
# Run with AWS_PROFILE=swellwatch. Only us-east-2 is allowed in this account.

terraform {
  required_version = ">= 1.10"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.6"
    }
  }

  # Created by hand (README "Plan", step 0.5), so destroy never deletes it.
  backend "s3" {
    bucket       = "swellwatch-tfstate-015441929001"
    key          = "swellwatch/terraform.tfstate"
    region       = "us-east-2"
    use_lockfile = true # S3-native locking: two applies cannot run at once
  }
}

provider "aws" {
  region = var.region
  default_tags {
    tags = { Project = "swellwatch" }
  }
}

data "aws_caller_identity" "current" {}

locals {
  name       = "swellwatch"
  account_id = data.aws_caller_identity.current.account_id
  site_url   = "https://${aws_cloudfront_distribution.site.domain_name}"
}
