terraform {
  required_version = ">= 1.14"

  # State in Cloudflare R2. The bucket is made by hand, because it must exist first. The rest of the settings come from
  # backend.hcl (see README.md) and the key from AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY.
  backend "s3" {
    bucket                      = "aethyrwatch-tfstate"
    key                         = "bootstrap/cloud.tfstate"
    region                      = "auto"
    use_lockfile                = true
    use_path_style              = true
    skip_credentials_validation = true
    skip_metadata_api_check     = true
    skip_region_validation      = true
    skip_requesting_account_id  = true
    skip_s3_checksum            = true
  }

  required_providers {
    vultr = {
      source  = "vultr/vultr"
      version = "2.34.1"
    }
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "5.30.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.9.1"
    }
  }
}

# VULTR_API_KEY and CLOUDFLARE_API_TOKEN from the environment
provider "vultr" {}
provider "cloudflare" {}
