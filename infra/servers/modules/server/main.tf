locals {
  label     = "aethyrwatch-${var.name}"
  telemetry = nonsensitive(var.telemetry_token != "") # whether there is one is no secret
  # Beside the server's image, whoever owns that
  agent_image = replace(split("@", var.release.image)[0], "/-server$/", "-agent")
  ubuntu      = 2284 # Ubuntu 24.04 LTS x64, https://api.vultr.com/v2/os

  # The only ports that are open. files/setup.sh gives the voice server the same media ports.
  ports = {
    server       = { protocol = "tcp", port = "13724" }
    signon       = { protocol = "tcp", port = "13726" }
    replays      = { protocol = "tcp", port = "13728" }
    voice-signon = { protocol = "tcp", port = "5222" }
    voice        = { protocol = "tcp", port = "13729" }
    game         = { protocol = "udp", port = "13730" }
    voice-media  = { protocol = "udp", port = "3850:4149" }
  }

  # One rule for each port and each source.
  rules = merge([for cidr in var.allowed_cidrs : {
    for name, p in local.ports : cidr == "0.0.0.0/0" ? name : "${name} ${cidr}" => merge(p, { cidr = cidr })
  }]...)

  files = merge({
    "/etc/aethyrwatch/agent.json" = { mode = "0600", content = jsonencode({
      server           = var.name
      panel_url        = "wss://panel.${var.domain}/api/agent/v1/connect"
      token_file       = "/etc/aethyrwatch/panel-token"
      volume           = "/srv/aethyrwatch"
      compose_file     = "/etc/aethyrwatch/compose.yaml"
      image_repository = split("@", var.release.image)[0]
      image_keys       = var.image_keys
      registry_login   = "/etc/aethyrwatch/docker"
      backup_recipient = var.backup_recipient
      backup_host      = "r2.cloudflarestorage.com"
      server_uid       = 65532
      packs            = "/var/lib/aethyrwatch/packs"
      fetch_pack       = "/usr/local/lib/aethyrwatch/fetch-pack"
      matches_per_core = var.matches_per_core == null ? "" : tostring(var.matches_per_core)
      profiler         = "http://127.0.0.1:6060/debug/pprof"
      metrics          = "/var/lib/aethyrwatch/metrics/aethyrwatch.prom"
    }) }
    "/etc/aethyrwatch/panel-token" = { mode = "0600", content = var.panel_token }
    "/etc/aethyrwatch/pack.curl" = { mode = "0600", content = <<-EOT
      # bucket https://${var.r2_host}/aethyrwatch-pack
      user = "${var.pack_access_key}:${var.pack_secret_key}"
      aws-sigv4 = "aws:amz:auto:s3"
      EOT
    }
    "/etc/aethyrwatch/setup.env" = { mode = "0600", content = <<-EOT
      FIRST_IMAGE=${var.release.image}
      AGENT_IMAGE=${local.agent_image}:${var.release.agent_version}
      AGENT_SHA256=${var.release.agent_sha256}
      EOT
    }
    "/etc/aethyrwatch/compose.yaml" = { mode = "0644", content = templatefile("${path.module}/files/compose.yaml", {
      max_ram       = var.max_ram
      record_inputs = var.record_inputs
    }) }
    "/etc/aethyrwatch/metadata.nft"                    = { mode = "0644", content = file("${path.module}/files/metadata.nft") }
    "/usr/local/sbin/aethyrwatch-setup"                = { mode = "0755", content = file("${path.module}/files/setup.sh") }
    "/usr/local/lib/aethyrwatch/fetch-pack"            = { mode = "0755", content = file("${path.module}/files/fetch-pack.sh") }
    "/etc/systemd/system/aethyrwatch-metadata.service" = { mode = "0644", content = file("${path.module}/files/aethyrwatch-metadata.service") }
    "/etc/systemd/system/aethyrwatch-setup.service"    = { mode = "0644", content = file("${path.module}/files/aethyrwatch-setup.service") }
    "/etc/systemd/system/aethyrwatch-agent.service"    = { mode = "0644", content = file("${path.module}/files/aethyrwatch-agent.service") }
    # No container without the firewall before the metadata service
    "/etc/systemd/system/docker.service.d/aethyrwatch.conf" = { mode = "0644", content = "[Unit]\nAfter=srv-aethyrwatch.mount aethyrwatch-metadata.service\nRequires=aethyrwatch-metadata.service\n" }
    "/etc/docker/daemon.json" = { mode = "0644", content = jsonencode({
      live-restore = true # an update of docker does not stop the matches
      log-driver   = "journald"
    }) }
    # The server's log has who wrote to whom, so it stays here for a week at most. Alloy sends the rest on.
    "/etc/systemd/journald.conf.d/aethyrwatch.conf" = { mode = "0644", content = <<-EOT
      [Journal]
      Storage=persistent
      SystemMaxUse=300M
      MaxRetentionSec=7day
      RateLimitIntervalSec=0
      EOT
    }
    "/etc/apt/apt.conf.d/52aethyrwatch" = { mode = "0644", content = "Unattended-Upgrade::Automatic-Reboot \"false\";\n" }
    }, nonsensitive(var.registry_login.token != "") ? { # whether there is one is no secret
    "/etc/aethyrwatch/docker/config.json" = { mode = "0600", content = jsonencode({
      auths = { "ghcr.io" = { auth = base64encode("${var.registry_login.username}:${var.registry_login.token}") } }
    }) }
    } : {}, local.telemetry ? {
    "/etc/aethyrwatch/alloy.alloy"                      = { mode = "0644", content = file("${path.module}/files/alloy.alloy") }
    "/etc/aethyrwatch/telemetry.yaml"                   = { mode = "0644", content = file("${path.module}/files/telemetry.yaml") }
    "/etc/systemd/system/aethyrwatch-telemetry.service" = { mode = "0644", content = file("${path.module}/files/aethyrwatch-telemetry.service") }
    "/etc/aethyrwatch/telemetry.env" = { mode = "0600", content = <<-EOT
      SERVER=${var.name}
      INGEST_URL=https://ingest.${var.domain}
      INGEST_TOKEN=${var.telemetry_token}
      EOT
    }
  } : {})

  # cloud-config is YAML, and JSON is YAML too: nothing here needs quoting by hand.
  cloud_config = "#cloud-config\n${jsonencode({
    hostname       = local.label
    ssh_pwauth     = false
    package_update = true
    packages       = ["docker.io", "docker-compose-v2", "nftables", "curl"]
    write_files = [for path in sort(keys(local.files)) : {
      path        = path
      permissions = local.files[path].mode
      encoding    = "gz+b64"
      content     = base64gzip(local.files[path].content)
    }]
    runcmd = concat([
      # No SSH at all. Vultr's web console is the way in.
      ["sh", "-c", "systemctl disable --now ssh.socket ssh.service; systemctl mask ssh.socket ssh.service"],
      # Vultr's image comes with ufw, which lets only SSH in. The firewall group below does that work for this machine.
      ["sh", "-c", "command -v ufw >/dev/null && ufw --force disable"],
      ["systemctl", "daemon-reload"],
      ["systemctl", "restart", "systemd-journald.service"],
      ["systemctl", "enable", "--now", "aethyrwatch-metadata.service"],
      ["systemctl", "enable", "aethyrwatch-setup.service", "aethyrwatch-agent.service"],
      # --no-block: setup tries again by itself, and cloud-init must not wait for that.
      ["systemctl", "start", "--no-block", "aethyrwatch-agent.service"],
      ], local.telemetry ? [
      ["systemctl", "enable", "aethyrwatch-telemetry.service"],
      ["systemctl", "start", "--no-block", "aethyrwatch-telemetry.service"],
    ] : [])
  })}\n"
}

# The accounts, the profiles and the agent's journal. Terraform refuses every plan that would delete it: to remove a server
# for good, see infra/servers/README.md.
resource "vultr_block_storage" "state" {
  label                = "${local.label}-state" # setup.sh finds the volume by its file system's label, not by this one
  region               = var.region
  size_gb              = var.state_size
  block_type           = "high_perf"
  attached_to_instance = vultr_instance.server.id
  live                 = true

  lifecycle {
    prevent_destroy = true
  }
}

resource "vultr_firewall_group" "server" {
  description = local.label
}

# A group with a rule drops all that no rule allows, and a group without one lets everything in. So this one is always there. Its
# source is an address for documentation, which nobody has.
resource "vultr_firewall_rule" "closed" {
  firewall_group_id = vultr_firewall_group.server.id
  protocol          = "tcp"
  ip_type           = "v4"
  subnet            = "192.0.2.1"
  subnet_size       = 32
  port              = "13724"
  notes             = "keeps the group closed"
}

resource "vultr_firewall_rule" "game" {
  for_each = local.rules

  firewall_group_id = vultr_firewall_group.server.id
  protocol          = each.value.protocol
  ip_type           = "v4" # the machine has no IPv6
  subnet            = split("/", each.value.cidr)[0]
  subnet_size       = tonumber(split("/", each.value.cidr)[1])
  port              = each.value.port
  notes             = each.key

  depends_on = [vultr_firewall_rule.closed]
}

# What makes the machine a new one: its size, or a higher generation. Nothing else does.
resource "terraform_data" "machine" {
  input = { plan = var.plan, generation = var.generation }
}

# VX1 plans boot from a volume like this. It holds nothing worth keeping. It is a resource of its own because Vultr does not
# delete a boot disk with its instance: one that the instance made itself would stay behind, and stay on the bill.
resource "vultr_block_storage" "boot" {
  label      = "${local.label}-boot"
  region     = var.region
  size_gb    = 30
  block_type = "high_perf" # the only bootable type
  bootable   = true
  os_id      = local.ubuntu

  lifecycle {
    create_before_destroy = true # the old one goes last: Vultr refuses while its instance is still being deleted
    ignore_changes        = [os_id, size_gb, attached_to_instance]
    replace_triggered_by  = [terraform_data.machine]
  }
}

resource "vultr_instance" "server" {
  label             = local.label
  hostname          = local.label
  region            = var.region
  plan              = var.plan
  os_id             = local.ubuntu
  firewall_group_id = vultr_firewall_group.server.id
  user_data         = local.cloud_config
  enable_ipv6       = false
  activation_email  = false
  tags              = ["aethyrwatch"]

  block_devices {
    block_id = vultr_block_storage.boot.id
    bootable = true
  }

  # The rules first: a group without rules lets everything in.
  depends_on = [vultr_firewall_rule.closed, vultr_firewall_rule.game]

  lifecycle {
    # A running machine never takes new user data, and changes of these must not replace it. They count when it is replaced
    # for its size or its generation.
    ignore_changes       = [user_data, os_id, hostname]
    replace_triggered_by = [terraform_data.machine]
  }
}

# Game traffic is not HTTP, so Cloudflare's proxy cannot carry it. The low TTL makes a new machine reachable within a minute.
resource "cloudflare_dns_record" "server" {
  zone_id = var.zone_id
  name    = "${var.host}.${var.domain}"
  type    = "A"
  content = vultr_instance.server.main_ip
  proxied = false
  ttl     = 60
  comment = "Game server ${var.name}, managed by infra/servers"
}
