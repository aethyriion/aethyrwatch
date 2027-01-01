output "zone_id" {
  value = data.cloudflare_zone.this.zone_id
}

output "r2_host" {
  value = "${var.cloudflare_account_id}.r2.cloudflarestorage.com"
}

data "vultr_kubernetes_kubeconfig" "this" {
  cluster_id = vultr_kubernetes.this.id
}

output "kubeconfig" {
  value     = base64decode(data.vultr_kubernetes_kubeconfig.this.kube_config)
  sensitive = true
}

output "tunnel_credentials" {
  description = "For cluster/secrets: the file cloudflared signs in with"
  sensitive   = true
  value = jsonencode({
    AccountTag   = var.cloudflare_account_id
    TunnelID     = cloudflare_zero_trust_tunnel_cloudflared.this.id
    TunnelSecret = random_bytes.tunnel.base64
  })
}

output "tunnel_id" {
  value = cloudflare_zero_trust_tunnel_cloudflared.this.id
}
