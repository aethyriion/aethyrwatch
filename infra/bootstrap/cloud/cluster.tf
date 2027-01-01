resource "vultr_kubernetes" "this" {
  label           = "aethyrwatch"
  region          = "ord"
  version         = var.kubernetes_version
  enable_firewall = true # changing it later replaces the cluster

  node_pools {
    label         = "main"
    plan          = "vhp-4c-8gb-amd" # 4 vCPUs, 8 GB: the budget in cluster/README.md is made for it
    node_quantity = 1
  }

  lifecycle {
    prevent_destroy = true
  }
}

# The nodes have public addresses, and nothing has to come in there: all traffic enters through the Cloudflare Tunnel, which
# dials out. The group lets everything in until it has a rule. This one lets pings in, and with it the rest is dropped.
resource "vultr_firewall_rule" "nodes" {
  firewall_group_id = vultr_kubernetes.this.firewall_group_id
  protocol          = "icmp"
  ip_type           = "v4"
  subnet            = "0.0.0.0"
  subnet_size       = 0
  notes             = "ping only; the first rule closes everything else"
}

# Who may reach the Kubernetes API. The Vultr provider (2.34.1) cannot set this yet, so its API is called directly; the call
# replaces the whole list. The key goes to curl through a pipe, never on its command line.
resource "terraform_data" "api_access" {
  triggers_replace = [vultr_kubernetes.this.id, sort(var.admin_cidrs)]

  provisioner "local-exec" {
    interpreter = ["bash", "-euo", "pipefail", "-c"]
    environment = {
      URL = "https://api.vultr.com/v2/kubernetes/clusters/${vultr_kubernetes.this.id}/access-control"
      RULES = jsonencode({ rules = [for c in sort(var.admin_cidrs) : {
        subnet = split("/", c)[0], subnet_size = tonumber(split("/", c)[1]), notes = "infra/bootstrap/cloud"
      }] })
    }
    command = <<-EOT
      printf 'header = "Authorization: Bearer %s"\n' "$VULTR_API_KEY" |
        curl --config - --fail-with-body --silent --show-error --output /dev/null \
          --retry 5 --request PUT --header 'Content-Type: application/json' --data "$RULES" "$URL"
    EOT
  }
}
