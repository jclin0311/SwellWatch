# The two services on ECS Fargate (ARM / Graviton), one task each:
#   surfalert:   the API, behind the internal ALB
#   surfservice: forecasts, with Redis beside it in the same task as its cache
#
# Terraform owns the task definitions' settings (CPU, environment, secrets).
# GitHub Actions owns which image runs: each deploy registers a new revision
# with the commit's image, which is why the services ignore task_definition.

locals {
  services = ["surfalert", "surfservice"]
  # The image a task definition starts with, before the first deploy pushes a
  # real one. Tasks cannot start until then; that is expected.
  bootstrap_tag = "not-deployed-yet"
}

# ---- Images ----

resource "aws_ecr_repository" "svc" {
  for_each             = toset(local.services)
  name                 = "${local.name}/${each.key}"
  image_tag_mutability = "IMMUTABLE" # one tag per commit, never overwritten
  force_delete         = true        # let destroy remove the images too
}

resource "aws_ecr_lifecycle_policy" "svc" {
  for_each   = aws_ecr_repository.svc
  repository = each.value.name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      description  = "keep the newest 10 images"
      selection    = { tagStatus = "any", countType = "imageCountMoreThan", countNumber = 10 }
      action       = { type = "expire" }
    }]
  })
}

# ---- Cluster, logs, permissions ----

resource "aws_ecs_cluster" "main" {
  name = local.name
}

resource "aws_cloudwatch_log_group" "svc" {
  for_each          = toset(local.services)
  name              = "/ecs/${local.name}/${each.key}"
  retention_in_days = 7
}

# The execution role is what ECS itself uses to start a task: pull the image,
# write logs, read the secrets. The code makes no AWS calls, so the tasks
# need no task role of their own.
resource "aws_iam_role" "task_execution" {
  name = "${local.name}-task-execution"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ecs-tasks.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy_attachment" "task_execution" {
  role       = aws_iam_role.task_execution.name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy"
}

resource "aws_iam_role_policy" "read_secrets" {
  name = "read-swellwatch-secrets"
  role = aws_iam_role.task_execution.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect = "Allow"
      Action = "secretsmanager:GetSecretValue"
      Resource = concat(
        [for s in aws_secretsmanager_secret.manual : s.arn],
        [aws_secretsmanager_secret.rabbitmq_url.arn, aws_secretsmanager_secret.rabbitmq_password.arn],
      )
    }]
  })
}

# ---- Service discovery: surfalert finds surfservice by name ----

resource "aws_service_discovery_private_dns_namespace" "main" {
  name = "${local.name}.local"
  vpc  = aws_vpc.main.id
}

resource "aws_service_discovery_service" "surfservice" {
  name = "surfservice" # surfservice.swellwatch.local
  dns_config {
    namespace_id   = aws_service_discovery_private_dns_namespace.main.id
    routing_policy = "MULTIVALUE"
    dns_records {
      type = "A"
      ttl  = 10
    }
  }
}

# ---- Internal ALB in front of surfalert ----

resource "aws_lb" "api" {
  name               = "${local.name}-api"
  internal           = true
  load_balancer_type = "application"
  subnets            = aws_subnet.private[*].id
  security_groups    = [aws_security_group.alb.id]
}

resource "aws_lb_target_group" "surfalert" {
  name                 = "${local.name}-surfalert"
  port                 = 8081
  protocol             = "HTTP"
  target_type          = "ip" # Fargate tasks register by IP
  vpc_id               = aws_vpc.main.id
  deregistration_delay = 15
  health_check {
    path                = "/healthz"
    matcher             = "200"
    interval            = 15
    healthy_threshold   = 2
    unhealthy_threshold = 3
  }
}

resource "aws_lb_listener" "http" {
  load_balancer_arn = aws_lb.api.arn
  port              = 80
  protocol          = "HTTP" # TLS ends at CloudFront; inside the VPC this hop is private
  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.surfalert.arn
  }
}

# ---- Task definitions ----

locals {
  secret = { for k, s in aws_secretsmanager_secret.manual : k => s.arn }

  log_config = { for svc in local.services : svc => {
    logDriver = "awslogs"
    options = {
      awslogs-group         = aws_cloudwatch_log_group.svc[svc].name
      awslogs-region        = var.region
      awslogs-stream-prefix = svc
    }
  } }
}

resource "aws_ecs_task_definition" "surfalert" {
  family                   = "${local.name}-surfalert"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512
  execution_role_arn       = aws_iam_role.task_execution.arn
  runtime_platform {
    cpu_architecture        = "ARM64"
    operating_system_family = "LINUX"
  }

  container_definitions = jsonencode([{
    name         = "surfalert"
    image        = "${aws_ecr_repository.svc["surfalert"].repository_url}:${local.bootstrap_tag}"
    essential    = true
    portMappings = [{ containerPort = 8081, protocol = "tcp" }]
    environment = [
      { name = "SURFSERVICE_URL", value = "http://surfservice.${local.name}.local:8082" },
      { name = "PUBLIC_URL", value = local.site_url },
      { name = "GOOGLE_CLIENT_ID", value = var.google_client_id },
      { name = "ALLOWED_EMAILS", value = var.allowed_emails },
      { name = "REPORT_RETENTION", value = "720h" },
      # The job API has no sign-in of its own: off in the cloud. MCP is on, with
      # OAuth sign-in, because Google sign-in is configured.
      { name = "ENABLE_JOB_API", value = "false" },
    ]
    secrets = [
      { name = "RABBITMQ_URL", valueFrom = aws_secretsmanager_secret.rabbitmq_url.arn },
      { name = "MONGO_URI", valueFrom = local.secret.mongo_uri },
      { name = "TELEGRAM_BOT_TOKEN", valueFrom = local.secret.telegram_bot_token },
      { name = "GOOGLE_CLIENT_SECRET", valueFrom = local.secret.google_client_secret },
    ]
    logConfiguration = local.log_config.surfalert
  }])
}

resource "aws_ecs_task_definition" "surfservice" {
  family                   = "${local.name}-surfservice"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512
  execution_role_arn       = aws_iam_role.task_execution.arn
  runtime_platform {
    cpu_architecture        = "ARM64"
    operating_system_family = "LINUX"
  }

  container_definitions = jsonencode([
    {
      name         = "surfservice"
      image        = "${aws_ecr_repository.svc["surfservice"].repository_url}:${local.bootstrap_tag}"
      essential    = true
      portMappings = [{ containerPort = 8082, protocol = "tcp" }]
      environment = [
        { name = "REDIS_ADDR", value = "localhost:6379" }, # the redis container in this same task
        { name = "PORT", value = "8082" },
        { name = "REFRESH_INTERVAL", value = "3h" },
        { name = "CACHE_TTL", value = "6h" },
      ]
      secrets = [
        { name = "RABBITMQ_URL", valueFrom = aws_secretsmanager_secret.rabbitmq_url.arn },
      ]
      dependsOn = [{ containerName = "redis", condition = "HEALTHY" }]
      healthCheck = {
        command     = ["CMD-SHELL", "wget -q -O /dev/null http://localhost:8082/healthz || exit 1"]
        interval    = 30
        timeout     = 5
        retries     = 3
        startPeriod = 30
      }
      logConfiguration = local.log_config.surfservice
    },
    {
      # Only a cache: if it is lost, surfservice fetches again. No disk writes.
      name      = "redis"
      image     = "public.ecr.aws/docker/library/redis:7-alpine"
      essential = true
      command   = ["redis-server", "--save", "", "--appendonly", "no"]
      healthCheck = {
        command  = ["CMD", "redis-cli", "ping"]
        interval = 10
        timeout  = 3
        retries  = 5
      }
      logConfiguration = local.log_config.surfservice
    },
  ])
}

# ---- Services ----

resource "aws_ecs_service" "surfalert" {
  name            = "surfalert"
  cluster         = aws_ecs_cluster.main.id
  task_definition = aws_ecs_task_definition.surfalert.arn
  desired_count   = 1 # the daily-report loop is safe with more, but one is enough
  launch_type     = "FARGATE"

  network_configuration {
    subnets          = aws_subnet.public[*].id
    security_groups  = [aws_security_group.surfalert.id]
    assign_public_ip = true
  }

  load_balancer {
    target_group_arn = aws_lb_target_group.surfalert.arn
    container_name   = "surfalert"
    container_port   = 8081
  }
  health_check_grace_period_seconds = 60

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  lifecycle {
    ignore_changes = [task_definition] # deploys from GitHub Actions set it
  }
  depends_on = [aws_lb_listener.http]
}

resource "aws_ecs_service" "surfservice" {
  name            = "surfservice"
  cluster         = aws_ecs_cluster.main.id
  task_definition = aws_ecs_task_definition.surfservice.arn
  desired_count   = 1
  launch_type     = "FARGATE"

  network_configuration {
    subnets          = aws_subnet.public[*].id
    security_groups  = [aws_security_group.surfservice.id]
    assign_public_ip = true
  }

  service_registries {
    registry_arn = aws_service_discovery_service.surfservice.arn
  }

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  lifecycle {
    ignore_changes = [task_definition]
  }
}
