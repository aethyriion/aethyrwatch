provider "kubernetes" {
  config_path = var.kubeconfig
}

provider "helm" {
  kubernetes = {
    config_path = var.kubeconfig
  }
}

locals {
  charts = "oci://ghcr.io/controlplaneio-fluxcd/charts"
  flux   = "0.66.0"
}

resource "kubernetes_namespace_v1" "flux" {
  metadata {
    name = "flux-system"
  }
}

# Flux decrypts cluster/secrets/*.sops.yaml with it.
resource "kubernetes_secret_v1" "age" {
  metadata {
    name      = "sops-age"
    namespace = kubernetes_namespace_v1.flux.metadata[0].name
  }
  data_wo          = { "age.agekey" = var.age_key }
  data_wo_revision = var.age_key_revision
}

# While the repository is private, Flux reads it with a deploy key: read-only, and good for this one repository.
resource "kubernetes_secret_v1" "git" {
  count = var.private ? 1 : 0

  metadata {
    name      = "git"
    namespace = kubernetes_namespace_v1.flux.metadata[0].name
  }
  data_wo = {
    identity    = var.deploy_key
    known_hosts = file("${path.module}/known_hosts")
  }
  data_wo_revision = var.deploy_key_revision
}

resource "helm_release" "operator" {
  name       = "flux-operator"
  namespace  = kubernetes_namespace_v1.flux.metadata[0].name
  repository = local.charts
  chart      = "flux-operator"
  version    = local.flux
  values     = [file("${path.module}/operator.yaml")]
}

resource "helm_release" "instance" {
  name       = "flux"
  namespace  = kubernetes_namespace_v1.flux.metadata[0].name
  repository = local.charts
  chart      = "flux-instance"
  version    = local.flux
  values = [file("${path.module}/instance.yaml"), yamlencode({ instance = { sync = {
    url        = var.private ? "ssh://git@github.com/${var.repository}.git" : "https://github.com/${var.repository}.git"
    pullSecret = var.private ? "git" : ""
  } } })]

  depends_on = [helm_release.operator, kubernetes_secret_v1.age, kubernetes_secret_v1.git]
}
