terraform {
  required_providers {
    googleworkspace = {
      source = "registry.opentofu.org/solcreek/googleworkspace"
    }
  }
}

# Starts from Application Default Credentials, impersonates the service account
# and acts as the administrator. No key is involved.
provider "googleworkspace" {
  impersonate_service_account = "workspace-iac@my-project.iam.gserviceaccount.com"
  subject                     = "admin@example.com"
}
