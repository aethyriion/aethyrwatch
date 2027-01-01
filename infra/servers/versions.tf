terraform {
  required_version = ">= 1.14"

  # OTF keeps the state and supplies the address when it runs this root.
  cloud {}

  required_providers {
    vultr = {
      source  = "vultr/vultr"
      version = "2.34.1"
    }
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "5.30.0"
    }
  }
}

# VULTR_API_KEY and CLOUDFLARE_API_TOKEN are sensitive environment variables of the OTF workspace.
provider "vultr" {
  rate_limit  = 100
  retry_limit = 3
}

provider "cloudflare" {}
