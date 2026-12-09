# RabbitMQ as a small Fargate service, found by the two services at
# rabbitmq.swellwatch.local through Cloud Map, like surfservice.
#
# Why not Amazon MQ: its smallest RabbitMQ broker here is mq.m7g.medium, about
# $85 a month, against roughly $12 for this task. The code is the same either
# way; only RABBITMQ_URL changes.
#
# Trade-off: the broker keeps its queues on the task's own disk, so messages
# waiting in a queue are lost if the task is replaced. The work is cheap to
# redo (the next refresh or daily report runs again), so that is accepted.

resource "random_password" "rabbitmq" {
  length  = 32
  special = false # letters and digits are safe inside a URL
}

resource "aws_secretsmanager_secret" "rabbitmq_password" {
  name                    = "swellwatch/rabbitmq-password"
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret_version" "rabbitmq_password" {
  secret_id     = aws_secretsmanager_secret.rabbitmq_password.id
  secret_string = random_password.rabbitmq.result
}

locals {
  # Plain AMQP: the traffic never leaves the VPC, and only the two services'
  # security groups may reach port 5672.
  rabbitmq_url = "amqp://swellwatch:${random_password.rabbitmq.result}@rabbitmq.${local.name}.local:5672/"
}

resource "aws_cloudwatch_log_group" "rabbitmq" {
  name              = "/ecs/${local.name}/rabbitmq"
  retention_in_days = 7
}

resource "aws_service_discovery_service" "rabbitmq" {
  name = "rabbitmq" # rabbitmq.swellwatch.local
  dns_config {
    namespace_id   = aws_service_discovery_private_dns_namespace.main.id
    routing_policy = "MULTIVALUE"
    dns_records {
      type = "A"
      ttl  = 10
    }
  }
}

resource "aws_ecs_task_definition" "rabbitmq" {
  family                   = "${local.name}-rabbitmq"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 1024 # RabbitMQ wants more than 512 MB to stay clear of its memory alarm
  execution_role_arn       = aws_iam_role.task_execution.arn
  runtime_platform {
    cpu_architecture        = "ARM64"
    operating_system_family = "LINUX"
  }

  container_definitions = jsonencode([{
    name         = "rabbitmq"
    image        = "public.ecr.aws/docker/library/rabbitmq:3.13-alpine" # the official image, mirrored on ECR Public
    essential    = true
    portMappings = [{ containerPort = 5672, protocol = "tcp" }]
    # Fargate turns the image's /var/lib/rabbitmq into a volume without keeping
    # its files' owner, so RabbitMQ cannot read its own Erlang cookie there and
    # stops at start-up (eacces). Run as the rabbitmq user from the start and
    # keep the cookie and the data under /tmp instead: nothing uses that volume.
    user = "rabbitmq"
    environment = [
      { name = "RABBITMQ_DEFAULT_USER", value = "swellwatch" },
      { name = "HOME", value = "/tmp" },                        # where Erlang keeps its cookie
      { name = "RABBITMQ_MNESIA_BASE", value = "/tmp/mnesia" }, # queues and definitions
    ]
    secrets = [
      { name = "RABBITMQ_DEFAULT_PASS", valueFrom = aws_secretsmanager_secret.rabbitmq_password.arn },
    ]
    # A port check: rabbitmq-diagnostics would need the cookie too.
    healthCheck = {
      command     = ["CMD-SHELL", "nc -z localhost 5672 || exit 1"]
      interval    = 30
      timeout     = 10
      retries     = 3
      startPeriod = 60
    }
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        awslogs-group         = aws_cloudwatch_log_group.rabbitmq.name
        awslogs-region        = var.region
        awslogs-stream-prefix = "rabbitmq"
      }
    }
  }])
}

resource "aws_ecs_service" "rabbitmq" {
  name            = "rabbitmq"
  cluster         = aws_ecs_cluster.main.id
  task_definition = aws_ecs_task_definition.rabbitmq.arn
  desired_count   = 1
  launch_type     = "FARGATE"

  # Never two brokers at once: the services would split between them. A change
  # stops the old task first, and the services reconnect to the new one (they
  # exit when the connection drops and ECS starts them again).
  deployment_minimum_healthy_percent = 0
  deployment_maximum_percent         = 100

  network_configuration {
    subnets          = aws_subnet.public[*].id
    security_groups  = [aws_security_group.rabbitmq.id]
    assign_public_ip = true # to pull the image; the security group lets nothing in from outside
  }

  service_registries {
    registry_arn = aws_service_discovery_service.rabbitmq.arn
  }
}
