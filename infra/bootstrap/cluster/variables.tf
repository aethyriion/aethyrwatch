variable "kubeconfig" {
  description = "Path of the kubeconfig: terraform -chdir=../cloud output -raw kubeconfig"
  type        = string
}

variable "age_key" {
  description = "The project's age private key (TF_VAR_age_key). It goes into the cluster and never into the state."
  type        = string
  ephemeral   = true
  sensitive   = true
}

variable "age_key_revision" {
  description = "Raise it when the key changes: Terraform cannot see the key itself."
  type        = number
  default     = 1
}

variable "repository" {
  type    = string
  default = "aethyriion/aethyrwatch"
}

variable "private" {
  description = "Is the repository private? Then Flux needs deploy_key. See ../README.md, \"Private forks\"."
  type        = bool
  default     = false
}

variable "deploy_key" {
  description = "Private half of the repository's read-only deploy key (TF_VAR_deploy_key). It never goes into the state."
  type        = string
  default     = null
  ephemeral   = true
  sensitive   = true
}

variable "deploy_key_revision" {
  description = "Raise it when the key changes"
  type        = number
  default     = 1
}
