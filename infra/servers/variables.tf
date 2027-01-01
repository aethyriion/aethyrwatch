# The values are variables of the OTF workspace; scripts/otf-workspace lists them. The defaults here are public facts.

variable "domain" {
  type    = string
  default = "aethyrwatch.gg"
}

variable "zone_id" {
  description = "Cloudflare zone of the domain (output zone_id of infra/bootstrap/cloud)"
  type        = string
}

variable "panel_tokens" {
  description = "Per server, the token its agent shows the panel. The panel stores only the SHA-256."
  type        = map(string)
  sensitive   = true
  validation {
    condition     = alltrue([for t in values(var.panel_tokens) : length(t) >= 32])
    error_message = "A panel token has at least 32 characters."
  }
}

variable "telemetry_tokens" {
  description = "Per server, the token it sends its figures, logs and profiles with: TOKEN_<SERVER> in the cluster's secret ingest"
  type        = map(string)
  default     = {}
  sensitive   = true
  validation {
    condition     = alltrue([for t in values(var.telemetry_tokens) : length(t) >= 32])
    error_message = "A telemetry token has at least 32 characters."
  }
}

variable "backup_recipient" {
  description = "age public key the backups are encrypted to. Its private key is on no server."
  type        = string
  validation {
    condition     = can(regex("^age1[0-9a-z]{50,}$", var.backup_recipient)) # age1... or the post-quantum age1pq1...
    error_message = "This is not an age public key."
  }
}

variable "r2_host" {
  description = "Cloudflare R2, for the backups and the data pack: <account id>.r2.cloudflarestorage.com"
  type        = string
  validation {
    condition     = can(regex("^[0-9a-f]{32}\\.r2\\.cloudflarestorage\\.com$", var.r2_host))
    error_message = "This is not an R2 host."
  }
}

variable "release" {
  description = "What a NEW machine starts with. A running server is updated from the panel, not here."
  type = object({
    image         = string # ghcr.io/aethyriion/aethyrwatch-server@sha256:...
    agent_version = string # the tag without agent-v
    agent_sha256  = string
  })
  validation {
    condition     = can(regex("^[a-z0-9./-]+@sha256:[0-9a-f]{64}$", var.release.image))
    error_message = "The image must be pinned: repository@sha256:..."
  }
  validation {
    condition     = can(regex("^[0-9a-f]{64}$", var.release.agent_sha256)) && can(regex("^[0-9]+\\.[0-9]+\\.[0-9]+$", var.release.agent_version))
    error_message = "The agent needs a version such as 1.2.3 and the SHA-256 of its binary."
  }
}

variable "pack_access_key" {
  description = "Access key ID of the R2 token that may only read the bucket aethyrwatch-pack"
  type        = string
  sensitive   = true
}

variable "pack_secret_key" {
  description = "Secret access key of the same token"
  type        = string
  sensitive   = true
}

variable "image_keys" {
  description = "Ed25519 public keys, base64: an image is used only when one of them signed it. Public facts: release.auto.tfvars"
  type        = list(string)
  validation {
    condition     = length(var.image_keys) > 0 && alltrue([for k in var.image_keys : can(regex("^[A-Za-z0-9+/]{43}=$", k))])
    error_message = "Give at least one key of 32 bytes in base64: infra/bootstrap/README.md says how to make one."
  }
}

# While our packages are private. Empty both when they are public; running machines then go on without them.
variable "registry_username" {
  description = "GitHub account that may only read our packages"
  type        = string
  default     = ""
}

variable "registry_token" {
  description = "Its classic token with read:packages and nothing else"
  type        = string
  default     = ""
  sensitive   = true
  validation {
    condition     = (var.registry_token == "") == (var.registry_username == "")
    error_message = "registry_username and registry_token go together."
  }
}

variable "tester_cidrs" {
  description = "Who may reach the game servers while local.public in main.tf is false. Kept out of git: they are people's addresses."
  type        = list(string)
  default     = []
  validation {
    condition     = alltrue([for c in var.tester_cidrs : can(cidrnetmask(c)) && try(tonumber(split("/", c)[1]) >= 24, false)])
    error_message = "Each entry is an IPv4 address with its size, /24 to /32, such as 203.0.113.7/32."
  }
  validation {
    condition     = length(var.tester_cidrs) <= 6 # 7 ports each, and Vultr takes 50 rules in a group
    error_message = "At most 6 entries."
  }
}
