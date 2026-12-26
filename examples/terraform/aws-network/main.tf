# The rest of a VPC, offline: an Elastic IP address, a NAT gateway, network
# ACLs and routes.
#
#   nimbus start --clouds azure,aws ; terraform init ; terraform apply
#
# Nimbus carries no packets, so nothing is translated, routed or filtered.
# What is real is how these depend on each other, which is what breaks a real
# apply: a NAT gateway needs a free address and an internet gateway, an address
# cannot be released while it is in use, a subnet has exactly one network ACL,
# and a route whose target is deleted stays and reads `blackhole`.

terraform {
  required_version = ">= 1.5"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }
}

provider "aws" {
  region = "us-east-1"

  access_key = "nimbus"
  secret_key = "nimbus"

  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
  skip_region_validation      = true

  endpoints {
    sts = "http://localhost:4702"
    ec2 = "http://localhost:4702"
  }
}

resource "aws_vpc" "v" {
  cidr_block = "10.9.0.0/16"
  tags       = { Name = "netv" }
}
resource "aws_subnet" "pub" {
  vpc_id     = aws_vpc.v.id
  cidr_block = "10.9.1.0/24"
  tags       = { Name = "pub" }
}
resource "aws_subnet" "priv" {
  vpc_id     = aws_vpc.v.id
  cidr_block = "10.9.2.0/24"
  tags       = { Name = "priv" }
}
resource "aws_internet_gateway" "g" { vpc_id = aws_vpc.v.id }
resource "aws_eip" "nat" {
  domain = "vpc"
  tags   = { Name = "nat-ip" }
}
resource "aws_nat_gateway" "n" {
  allocation_id = aws_eip.nat.id
  subnet_id     = aws_subnet.pub.id
  tags          = { Name = "out" }
  depends_on    = [aws_internet_gateway.g]
}
resource "aws_route_table" "priv" {
  vpc_id = aws_vpc.v.id
  tags   = { Name = "priv-rt" }
}
resource "aws_route" "out" {
  route_table_id         = aws_route_table.priv.id
  destination_cidr_block = "0.0.0.0/0"
  nat_gateway_id         = aws_nat_gateway.n.id
}
resource "aws_route_table_association" "priv" {
  subnet_id      = aws_subnet.priv.id
  route_table_id = aws_route_table.priv.id
}
resource "aws_network_acl" "a" {
  vpc_id     = aws_vpc.v.id
  subnet_ids = [aws_subnet.priv.id]
  ingress {
    protocol   = "tcp"
    rule_no    = 100
    action     = "allow"
    cidr_block = "10.9.0.0/16"
    from_port  = 443
    to_port    = 443
  }
  egress {
    protocol   = "-1"
    rule_no    = 100
    action     = "allow"
    cidr_block = "0.0.0.0/0"
    from_port  = 0
    to_port    = 0
  }
  tags = { Name = "priv-acl" }
}
resource "aws_network_acl_rule" "extra" {
  network_acl_id = aws_network_acl.b.id
  rule_number    = 200
  protocol       = "udp"
  rule_action    = "deny"
  egress         = false
  cidr_block     = "10.0.0.0/8"
  from_port      = 53
  to_port        = 53
}
resource "aws_network_acl" "b" { vpc_id = aws_vpc.v.id }

output "nat_public_ip" {
  value = aws_nat_gateway.n.public_ip
}

output "private_route_table" {
  value = aws_route_table.priv.id
}

output "nat_gateway" {
  value = aws_nat_gateway.n.id
}
