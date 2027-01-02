variable "server" {
  type = object({ image = string, pack = string, signup_code = string, players = number, until = string })
}

variable "ports" {
  description = "The game's ports, as of a real server"
  type        = map(object({ protocol = string, port = string }))
}

variable "domain" { type = string }
variable "zone_id" { type = string }
variable "r2_host" { type = string }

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
