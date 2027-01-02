variable "server" {
  type = object({ image = string, signup_code = string, players = number, until = string })
}

variable "ports" {
  description = "The game's ports, as of a real server"
  type        = map(object({ protocol = string, port = string }))
}

variable "domain" { type = string }
variable "zone_id" { type = string }
variable "r2_host" { type = string }

variable "panel_token" {
  description = "Of the server test in the panel, and of no other"
  type        = string
  sensitive   = true
}

variable "agent" {
  description = "As on a new real server"
  type        = object({ version = string, sha256 = string })
}

variable "image_keys" { type = list(string) }
variable "backup_recipient" { type = string }

variable "registry_login" {
  description = "For private packages; empty strings: none"
  type        = object({ username = string, token = string })
  sensitive   = true
}

variable "pack_access_key" {
  type      = string
  sensitive = true
}

variable "pack_secret_key" {
  type      = string
  sensitive = true
}
