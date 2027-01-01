variable "cloudflare_account_id" {
  type = string
  validation {
    condition     = can(regex("^[0-9a-f]{32}$", var.cloudflare_account_id))
    error_message = "The account ID is 32 hex digits."
  }
}

variable "domain" {
  type    = string
  default = "aethyrwatch.gg"
}

variable "kubernetes_version" {
  description = "https://api.vultr.com/v2/kubernetes/versions. A new version replaces the node: see README.md."
  type        = string
  default     = "v1.36.8+1"
}

variable "admin_cidrs" {
  description = "The public IPv4 ranges that may reach the Kubernetes API, such as [\"203.0.113.7/32\"]"
  type        = list(string)
  validation {
    condition = length(var.admin_cidrs) > 0 && alltrue([
      for c in var.admin_cidrs : can(cidrhost(c, 0)) && try(cidrhost(c, 0) == split("/", c)[0] && tonumber(split("/", c)[1]) >= 16, false)
    ])
    error_message = "Give at least one network, without host bits and no larger than a /16. An empty list would open the API to everyone."
  }
}
