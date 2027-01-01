variable "name" {
  type = string
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,19}$", var.name))
    error_message = "A server's name is short: lower-case letters, digits and hyphens."
  }
}

variable "region" { type = string }

variable "plan" {
  description = "A VX1 plan. With or without local NVMe (-480s and so on) it boots from Block Storage; local NVMe stays unused."
  type        = string
  validation {
    condition     = startswith(var.plan, "vx1-")
    error_message = "The module boots from Block Storage, which only VX1 plans can."
  }
}

variable "host" {
  description = "The name in the domain, such as play"
  type        = string
}

variable "state_size" {
  description = "GB of the volume for the accounts, at least 10. It can grow, never shrink."
  type        = number
}

variable "max_ram" {
  description = "GB the server may use. Keep 4 GB of the plan's memory for the system."
  type        = number
}

variable "generation" {
  description = "Raise it by one to replace the machine without another change. The accounts are on the volume and stay."
  type        = number
}

variable "domain" { type = string }
variable "zone_id" { type = string }

variable "panel_token" {
  type      = string
  sensitive = true
}

variable "telemetry_token" {
  description = "For ingest.<domain>: figures, logs and profiles. Empty: the machine sends none."
  type        = string
  sensitive   = true
}

variable "backup_recipient" { type = string }
variable "r2_host" { type = string }

variable "release" {
  type = object({ image = string, agent_version = string, agent_sha256 = string })
}

variable "pack_access_key" {
  type      = string
  sensitive = true
}

variable "pack_secret_key" {
  type      = string
  sensitive = true
}

variable "matches_per_core" {
  description = "Full matches per physical core, 1 to 2 (OW174_MATCHES_PER_CORE); null leaves the server's default, 1. The agent sets it once on a new machine; on a running one, set it in the panel."
  type        = number
  validation {
    condition     = var.matches_per_core == null ? true : var.matches_per_core >= 1 && var.matches_per_core <= 2
    error_message = "The server takes 1 to 2."
  }
}

variable "record_inputs" {
  description = "Record every player's moves and shots, about 40 MB a match, for 14 days or 1 GB (OW174_INPUT_RECORD). Say so in the notice to the players first."
  type        = bool
}

variable "image_keys" { type = list(string) }

variable "registry_login" {
  description = "For private packages; empty strings: none"
  type        = object({ username = string, token = string })
  sensitive   = true
}

variable "allowed_cidrs" {
  description = "Who may reach the game's ports"
  type        = list(string)
}
