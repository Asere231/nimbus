# Containers that really run, on Azure.
#
# Until Milestone 15 this was the one thing Azure could not do here: AWS
# runs a Lambda in AWS's own base image and GCP runs a Cloud Run service in
# any image the daemon can pull, while Azure ran a Kubernetes cluster and a
# VM and nothing in between.
#
# FOUR containers come out of this one resource: the app and its cache
# sidecar, twice over, because min_replicas is 2. Both of those are real --
# the sidecar is reachable on localhost from the app, as it is in Azure,
# and requests are spread across the replicas round robin. See the
# template below for how to check each.
#
#   1. nimbus start --clouds azure          (in another terminal)
#   2. terraform init && terraform apply
#   3. curl -k "https://$(terraform output -raw fqdn)/"
#        -> whatever the image serves, proxied through Nimbus, so the
#           request shows up in the activity feed at localhost:4700
#   4. docker ps --filter label=nimbus.resource
#        -> two app containers and two caches
#   5. terraform destroy
#
# The FQDN is {app}.{envlabel}.{region}.containerapps.nimbus.localhost, as
# real Azure's is {app}.{envlabel}.{region}.azurecontainerapps.io, so two
# environments can each hold an app of the same name. Nimbus mints a TLS
# certificate for each environment's domain from its own CA, so nothing
# extra has to be trusted.
#
# The suffix also carries Nimbus's port, as the storage and Key Vault ones
# do, because binding 443 needs root.
#
# Two things measured here against azurerm 4.81.0:
#
#   * **azurerm polls the RESOURCE, not an operation.** There is not one
#     Azure-AsyncOperation request in a debug log of this apply: it PUTs,
#     then re-reads the app until provisioningState is Succeeded. Same as
#     GKE, and the opposite of Cloud Run, which ignores its service and
#     polls the operation. So the create is long-running through
#     Hook.Provision and the apply genuinely waits -- proven with an image
#     that had to be pulled: 27 seconds, and the container was answering
#     the instant the apply returned.
#   * **azurerm calls `listSecrets` right after creating an app.** It
#     tolerates an empty answer, so this never failed -- but Nimbus
#     answered the generic `{}` and put a red "unimplemented action" line
#     in the activity feed for something that was working, which is how
#     people learn to ignore the colour. It answers the app's secrets now,
#     and a plain read of the app never has their values in it.

terraform {
  required_version = ">= 1.5"
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "~> 4.0"
    }
  }
}

provider "azurerm" {
  features {}

  subscription_id = "00000000-0000-0000-0000-000000000000"
  tenant_id       = "00000000-0000-0000-0000-000000000001"
  client_id       = "00000000-0000-0000-0000-000000000002"
  client_secret   = "nimbus"

  resource_provider_registrations = "none"
  metadata_host                   = var.nimbus_host
}

variable "nimbus_host" {
  type    = string
  default = "localhost:4701"
}

variable "image" {
  type        = string
  default     = "nginx:alpine"
  description = <<-EOT
    The image to run. Anything the Docker daemon can pull works, because
    the engine behind this is the same one Cloud Run uses. Pre-pull it
    while online if you want the apply to be fast: docker pull nginx:alpine
  EOT
}

resource "azurerm_resource_group" "rg" {
  name     = "rg-nimbus-app"
  location = "eastus"
}

# A workspace, because a Container Apps environment takes one and because
# it is where the app's output goes once Log Analytics can hold it. With no
# workspace the output stays in the container's console only, which is what
# real Azure does too.
resource "azurerm_log_analytics_workspace" "logs" {
  name                = "law-nimbus"
  location            = azurerm_resource_group.rg.location
  resource_group_name = azurerm_resource_group.rg.name
  sku                 = "PerGB2018"
  retention_in_days   = 30
}

resource "azurerm_container_app_environment" "env" {
  name                       = "cae-nimbus"
  location                   = azurerm_resource_group.rg.location
  resource_group_name        = azurerm_resource_group.rg.name
  log_analytics_workspace_id = azurerm_log_analytics_workspace.logs.id
}

resource "azurerm_container_app" "web" {
  name                         = "web"
  container_app_environment_id = azurerm_container_app_environment.env.id
  resource_group_name          = azurerm_resource_group.rg.name
  revision_mode                = "Single"

  template {
    container {
      name   = "main"
      image  = var.image
      cpu    = 0.25
      memory = "0.5Gi"

      env {
        name  = "GREETING"
        value = "hello from nimbus"
      }
    }

    # A SIDECAR. Every container in the template runs, as a group sharing
    # one network namespace -- so the main container reaches this one on
    # localhost:6379, exactly as it does in real Container Apps. Verify it
    # from inside the app:
    #
    #   docker exec $(docker ps -qf label=nimbus.role=service | head -1) \
    #     sh -c 'nc -z 127.0.0.1 6379 && echo reachable'
    #
    # It publishes no port of its own: Docker refuses that for a container
    # that does not own its namespace, and Azure does not expose a sidecar
    # either.
    container {
      name   = "cache"
      image  = "redis:alpine"
      cpu    = 0.25
      memory = "0.5Gi"
    }

    # min_replicas is REAL here: two copies of the whole group run -- two
    # app containers and two caches -- and requests are spread across them
    # round robin. Count them with
    #
    #   docker ps --filter label=nimbus.role=service
    #
    # max_replicas is how far the app scales under load. With no scale rule
    # of its own it gets Azure's default, one replica for every 10
    # requests a second, and Nimbus runs at most 8. Set min_replicas to 0
    # and it goes to none after five quiet minutes, and the next request
    # starts it again.
    min_replicas = 2
    max_replicas = 10
  }

  # targetPort is what the image listens on INSIDE the container. The
  # engine defaults to 8080, which is Cloud Run's convention and wrong for
  # most Azure images, so this matters.
  ingress {
    external_enabled = true
    target_port      = 80

    traffic_weight {
      percentage      = 100
      latest_revision = true
    }
  }
}

# A JOB: containers that run to an end, where the app above runs until it is
# taken away. Applying it starts nothing. Start it, and see how it went, with
#
#   az containerapp job start -n report -g rg-nimbus-app
#   az containerapp job execution list -n report -g rg-nimbus-app -o table
#
# schedule_trigger_config, with a cron_expression in UTC, starts a job by
# itself instead. event_trigger_config starts one when messages arrive on a
# Nimbus storage queue, with an azure-queue scale rule.
resource "azurerm_container_app_job" "report" {
  name                         = "report"
  location                     = azurerm_resource_group.rg.location
  container_app_environment_id = azurerm_container_app_environment.env.id
  resource_group_name          = azurerm_resource_group.rg.name
  replica_timeout_in_seconds   = 60
  replica_retry_limit          = 1

  manual_trigger_config {
    parallelism              = 1
    replica_completion_count = 1
  }

  # In the container's environment, and in no plain read of the job.
  secret {
    name  = "report-token"
    value = "not-a-real-token"
  }

  template {
    container {
      name    = "main"
      image   = var.image
      cpu     = 0.25
      memory  = "0.5Gi"
      command = ["/bin/sh", "-c"]
      args    = ["sleep 5; echo report written with a token of $${#TOKEN} characters"]

      env {
        name        = "TOKEN"
        secret_name = "report-token"
      }
    }
  }
}

output "fqdn" {
  value       = azurerm_container_app.web.ingress[0].fqdn
  description = "curl -k https://<this>/"
}

output "workspace_customer_id" {
  value = azurerm_log_analytics_workspace.logs.workspace_id
}
