# One VPC in two availability zones (an ALB needs two).
#
# Public subnets hold the Fargate tasks. Each task gets a public IP so it can
# reach ECR, Telegram, the forecast APIs and Atlas without a NAT gateway (about
# $33 a month saved). Security groups still let nothing in except from the ALB.
#
# Private subnets hold the internal ALB: no route to or from the internet. CloudFront reaches the ALB through a VPC origin.

data "aws_availability_zones" "available" {
  state = "available"
}

locals {
  azs = slice(data.aws_availability_zones.available.names, 0, 2)
}

resource "aws_vpc" "main" {
  cidr_block           = "10.42.0.0/16"
  enable_dns_support   = true
  enable_dns_hostnames = true # needed for Cloud Map's private DNS
  tags                 = { Name = local.name }
}

# Also required by CloudFront VPC origins, even though the ALB is private.
resource "aws_internet_gateway" "main" {
  vpc_id = aws_vpc.main.id
  tags   = { Name = local.name }
}

resource "aws_subnet" "public" {
  count             = 2
  vpc_id            = aws_vpc.main.id
  availability_zone = local.azs[count.index]
  cidr_block        = cidrsubnet(aws_vpc.main.cidr_block, 8, count.index) # 10.42.0.0/24, 10.42.1.0/24
  tags              = { Name = "${local.name}-public-${local.azs[count.index]}" }
}

resource "aws_subnet" "private" {
  count             = 2
  vpc_id            = aws_vpc.main.id
  availability_zone = local.azs[count.index]
  cidr_block        = cidrsubnet(aws_vpc.main.cidr_block, 8, 10 + count.index) # 10.42.10.0/24, 10.42.11.0/24
  tags              = { Name = "${local.name}-private-${local.azs[count.index]}" }
}

resource "aws_route_table" "public" {
  vpc_id = aws_vpc.main.id
  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.main.id
  }
  tags = { Name = "${local.name}-public" }
}

resource "aws_route_table_association" "public" {
  count          = 2
  subnet_id      = aws_subnet.public[count.index].id
  route_table_id = aws_route_table.public.id
}

# Only the VPC's own local route: nothing here talks to the internet.
resource "aws_route_table" "private" {
  vpc_id = aws_vpc.main.id
  tags   = { Name = "${local.name}-private" }
}

resource "aws_route_table_association" "private" {
  count          = 2
  subnet_id      = aws_subnet.private[count.index].id
  route_table_id = aws_route_table.private.id
}

# ---- Security groups: who may talk to whom ----

# The ALB is internal, so only addresses inside the VPC can reach it at all:
# CloudFront's VPC origin endpoints, which live in these subnets.
resource "aws_security_group" "alb" {
  name        = "${local.name}-alb"
  description = "Internal ALB: HTTP from inside the VPC (CloudFront VPC origin)"
  vpc_id      = aws_vpc.main.id
}

# CloudFront's VPC origin reaches the ALB through ENIs it puts in our private
# subnets, but the packets keep CloudFront's public source IPs, so a rule for
# the VPC CIDR never matches. AWS creates this security group with the VPC
# origin and puts it on those ENIs: allowing it lets in CloudFront and nothing else.
data "aws_security_group" "cloudfront_vpc_origin" {
  vpc_id = aws_vpc.main.id
  name   = "CloudFront-VPCOrigins-Service-SG"

  depends_on = [aws_cloudfront_vpc_origin.api]
}

resource "aws_vpc_security_group_ingress_rule" "alb_http" {
  security_group_id            = aws_security_group.alb.id
  referenced_security_group_id = data.aws_security_group.cloudfront_vpc_origin.id
  ip_protocol                  = "tcp"
  from_port                    = 80
  to_port                      = 80
}

resource "aws_vpc_security_group_egress_rule" "alb_to_surfalert" {
  security_group_id            = aws_security_group.alb.id
  referenced_security_group_id = aws_security_group.surfalert.id
  ip_protocol                  = "tcp"
  from_port                    = 8081
  to_port                      = 8081
}

resource "aws_security_group" "surfalert" {
  name        = "${local.name}-surfalert"
  description = "surfalert tasks: the API, from the ALB only"
  vpc_id      = aws_vpc.main.id
}

resource "aws_vpc_security_group_ingress_rule" "surfalert_from_alb" {
  security_group_id            = aws_security_group.surfalert.id
  referenced_security_group_id = aws_security_group.alb.id
  ip_protocol                  = "tcp"
  from_port                    = 8081
  to_port                      = 8081
}

resource "aws_security_group" "surfservice" {
  name        = "${local.name}-surfservice"
  description = "surfservice tasks: the forecast API, from surfalert only"
  vpc_id      = aws_vpc.main.id
}

resource "aws_vpc_security_group_ingress_rule" "surfservice_from_surfalert" {
  security_group_id            = aws_security_group.surfservice.id
  referenced_security_group_id = aws_security_group.surfalert.id
  ip_protocol                  = "tcp"
  from_port                    = 8082
  to_port                      = 8082
}

# Both services call out to the internet (ECR, Telegram, Google, Atlas, NOAA,
# Open-Meteo) and to each other and RabbitMQ.
resource "aws_vpc_security_group_egress_rule" "tasks_out" {
  for_each          = { surfalert = aws_security_group.surfalert.id, surfservice = aws_security_group.surfservice.id }
  security_group_id = each.value
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

resource "aws_security_group" "rabbitmq" {
  name        = "${local.name}-rabbitmq"
  description = "RabbitMQ task: AMQP from the two services only"
  vpc_id      = aws_vpc.main.id
}

resource "aws_vpc_security_group_ingress_rule" "rabbitmq_from_tasks" {
  for_each                     = { surfalert = aws_security_group.surfalert.id, surfservice = aws_security_group.surfservice.id }
  security_group_id            = aws_security_group.rabbitmq.id
  referenced_security_group_id = each.value
  ip_protocol                  = "tcp"
  from_port                    = 5672
  to_port                      = 5672
}

# To pull its image from ECR Public.
resource "aws_vpc_security_group_egress_rule" "rabbitmq_out" {
  security_group_id = aws_security_group.rabbitmq.id
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}
