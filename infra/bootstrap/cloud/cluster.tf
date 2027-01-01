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
    ignore_changes  = [vpc_id] # Vultr picks one itself, and the provider would replace the cluster to take it away
  }
}

# The nodes have public addresses, and nothing has to come in there: all traffic enters through the Cloudflare Tunnel, which
# dials out. The group lets everything in until it has a rule, and counts IPv4 and IPv6 apart: with a rule for IPv4 alone, SSH
# was open to the world over IPv6. These two let pings in, and with them the rest is dropped.
resource "vultr_firewall_rule" "nodes" {
  for_each = { v4 = "0.0.0.0", v6 = "::" }

  firewall_group_id = vultr_kubernetes.this.firewall_group_id
  protocol          = "icmp"
  ip_type           = each.key
  subnet            = each.value
  subnet_size       = 0
  notes             = "ping only; the first rule closes everything else"
}

moved {
  from = vultr_firewall_rule.nodes
  to   = vultr_firewall_rule.nodes["v4"]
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
