# OAuth: a service-account key, and the token it exchanges for.
#
# Everywhere else in Nimbus's GCP surface the credential is taken on
# faith -- `access_token = "nimbus"` is a string the provider sends and
# nothing looks at. Here a key Nimbus ISSUED signs a JWT assertion, Nimbus
# verifies it against the public half it kept, and only then mints a
# token. A key Nimbus did not issue is refused.
#
#   nimbus start --clouds gcp --enforce-iam   (in another terminal)
#   terraform init && terraform apply
#   ./verify.sh
#   terraform destroy
#
# No Docker needed. `--enforce-iam` is what makes the second half of
# verify.sh a refusal rather than a formality: without it nothing is ever
# denied, and the example still applies cleanly while proving half as
# much.
#
# # The chicken and the egg
#
# Terraform has to create the service account and its key before any key
# exists to authenticate with -- so the provider below uses the
# unrestricted default identity to bootstrap, and `verify.sh` is what
# actually uses the key. Azure's rbac-enforced example needed two root
# modules for the same reason; here one is enough, because the google
# provider makes no startup calls at all and so cannot be locked out
# while configuring itself.

terraform {
  required_version = ">= 1.5"
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.0"
    }
    local = {
      source  = "hashicorp/local"
      version = "~> 2.0"
    }
  }
}

provider "google" {
  project = var.project
  region  = var.region
  zone    = "${var.region}-a"

  # The bootstrap credential, and the thing this example exists to
  # replace. It is not member-shaped, so it resolves to the unrestricted
  # default -- which is how every other example here works.
  access_token = "nimbus"

  # One attribute per service, not a block -- the google provider's shape,
  # where the aws one takes an `endpoints {}`. The trailing slash matters,
  # and some carry their version while others do not: iam_custom_endpoint
  # includes it, which is why that one has no "v1".
  compute_custom_endpoint          = "${var.nimbus_endpoint}/compute/v1/"
  iam_custom_endpoint              = "${var.nimbus_endpoint}/"
  resource_manager_custom_endpoint = "${var.nimbus_endpoint}/v1/"
}

variable "project" {
  type    = string
  default = "nimbus-local"
}

variable "region" {
  type    = string
  default = "us-central1"
}

variable "nimbus_endpoint" {
  type        = string
  default     = "http://localhost:4703"
  description = "Nimbus's GCP port. The token endpoint is NOT configured here -- the key file names it."
}

# --- the identity, and the credential ---------------------------------------

resource "google_service_account" "app" {
  account_id   = "oauth-reader"
  display_name = "authenticates with a key, reads networks, cannot create one"
}

# Creating this takes about ten seconds: the provider sleeps for IAM
# propagation after creating a service account and again after a key, and
# nothing Nimbus returns shortens it -- the same client-side wait azurerm
# does on a resource group.
resource "google_service_account_key" "app" {
  service_account_id = google_service_account.app.name
}

# The key file, on disk, for a real client to use.
#
# `private_key` is base64 of the whole JSON key file, and the file carries
# its own `token_uri` pointing back at Nimbus. That is the entire
# mechanism: there is no `oauth2_custom_endpoint` in the google provider
# and none is needed, because google-auth REQUIRES token_uri from the key
# file and posts the JWT-bearer flow to whatever it finds there.
resource "local_sensitive_file" "key" {
  filename        = "${path.module}/nimbus-key.json"
  content         = base64decode(google_service_account_key.app.private_key)
  file_permission = "0600"
}

# --- what the key is allowed to do ------------------------------------------
#
# compute.viewer and nothing more, so verify.sh can show both halves: the
# token works, and the policy still decides.

resource "google_project_iam_member" "reader" {
  project = var.project
  role    = "roles/compute.viewer"
  member  = "serviceAccount:${google_service_account.app.email}"
}

# Something to read, so "allowed" has an answer rather than an empty list.
resource "google_compute_network" "vpc" {
  name                    = "oauth-example"
  auto_create_subnetworks = false
}

output "service_account" {
  value = google_service_account.app.email
}

output "key_file" {
  value       = local_sensitive_file.key.filename
  description = "A real service-account key file. Its token_uri points at Nimbus, which is what makes it work offline."
}

output "next" {
  value = "./verify.sh"
}
