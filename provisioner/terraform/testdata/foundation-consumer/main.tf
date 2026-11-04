terraform {
  required_providers {
    coder = {
      source = "coder/coder"
    }
    http = {
      source = "hashicorp/http"
    }
  }
}

data "coder_foundation" "current" {}

data "http" "discovery" {
  url = "https://registry.terraform.io/.well-known/terraform.json"
  request_headers = {
    Authorization = "Bearer ${data.coder_foundation.current.sensitive_outputs.token}"
  }
}

data "coder_parameter" "region" {
  name    = "region"
  type    = "string"
  default = data.coder_foundation.current.outputs.region
}

data "coder_parameter" "modules_path" {
  name    = "modules_path"
  type    = "string"
  default = jsondecode(data.http.discovery.response_body)["modules.v1"]
}

resource "terraform_data" "agent_env" {
  input = {
    REGION       = data.coder_foundation.current.outputs.region
    DATABASE_URL = data.coder_foundation.current.sensitive_outputs.database_url
  }
}

module "network" {
  source = "./network"
}

output "database_url" {
  value     = data.coder_foundation.current.sensitive_outputs.database_url
  sensitive = true
}

output "region" {
  value = data.coder_foundation.current.outputs.region
}
