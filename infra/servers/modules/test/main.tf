# One machine that is thrown away. It has an agent, so the panel can manage it, and no volume: its accounts go with it. What it runs may
# be a version that nobody has reviewed yet. So it holds two secrets, for root alone: the key that reads the data pack, and a panel token
# of its own, which is good for the server "test" and no other.
locals {
  name   = "test" # in the panel
  label  = "aethyrwatch-test"
  region = "ord"
  ubuntu = 2284 # Ubuntu 24.04 LTS x64, https://api.vultr.com/v2/os
  server = "${path.module}/../server/files"

  files = merge({
    "/etc/aethyrwatch/agent.json" = { mode = "0600", content = jsonencode({
      server           = local.name
      panel_url        = "wss://panel.${var.domain}/api/agent/v1/connect"
      token_file       = "/etc/aethyrwatch/panel-token"
      volume           = "/srv/aethyrwatch"
      compose_file     = "/etc/aethyrwatch/compose.yaml"
      image_repository = split(":", var.server.image)[0]
      image_keys       = var.image_keys
      registry_login   = "/etc/aethyrwatch/docker"
      backup_recipient = var.backup_recipient
      backup_host      = "r2.cloudflarestorage.com"
      server_uid       = 65532
      packs            = "/var/lib/aethyrwatch/packs"
      fetch_pack       = "/usr/local/lib/aethyrwatch/fetch-pack"
    }) }
    "/etc/aethyrwatch/panel-token" = { mode = "0600", content = var.panel_token }
    "/etc/aethyrwatch/pack.curl" = { mode = "0600", content = <<-EOT
      # bucket https://${var.r2_host}/aethyrwatch-pack
      user = "${var.pack_access_key}:${var.pack_secret_key}"
      aws-sigv4 = "aws:amz:auto:s3"
      EOT
    }
    "/etc/aethyrwatch/setup.env" = { mode = "0600", content = <<-EOT
      IMAGE=${var.server.image}
      PLAYERS=${var.server.players}
      SIGNUP_CODE=${var.server.signup_code}
      AGENT_IMAGE=${replace(split(":", var.server.image)[0], "/-server$/", "-agent")}:${var.agent.version}
      AGENT_SHA256=${var.agent.sha256}
      EOT
    }
    "/etc/aethyrwatch/compose.yaml" = { mode = "0600", content = templatefile("${local.server}/compose.yaml", {
      max_ram       = 5
      record_inputs = false
    }) }
    "/etc/aethyrwatch/metadata.nft"                    = { mode = "0644", content = file("${local.server}/metadata.nft") }
    "/usr/local/sbin/aethyrwatch-setup"                = { mode = "0755", content = file("${path.module}/files/setup.sh") }
    "/usr/local/lib/aethyrwatch/fetch-pack"            = { mode = "0755", content = file("${local.server}/fetch-pack.sh") }
    "/etc/systemd/system/aethyrwatch-metadata.service" = { mode = "0644", content = file("${local.server}/aethyrwatch-metadata.service") }
    "/etc/systemd/system/aethyrwatch-setup.service"    = { mode = "0644", content = file("${local.server}/aethyrwatch-setup.service") }
    "/etc/systemd/system/aethyrwatch-agent.service"    = { mode = "0644", content = file("${local.server}/aethyrwatch-agent.service") }
    # No container without the firewall before the metadata service
    "/etc/systemd/system/docker.service.d/aethyrwatch.conf" = { mode = "0644", content = "[Unit]\nAfter=aethyrwatch-metadata.service\nRequires=aethyrwatch-metadata.service\n" }
    }, nonsensitive(var.registry_login.token != "") ? { # whether there is one is no secret
    "/etc/aethyrwatch/docker/config.json" = { mode = "0600", content = jsonencode({
      auths = { "ghcr.io" = { auth = base64encode("${var.registry_login.username}:${var.registry_login.token}") } }
    }) }
  } : {})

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
    runcmd = [
      # No SSH at all, and the firewall group below instead of ufw, as on a real server.
      ["sh", "-c", "systemctl disable --now ssh.socket ssh.service; systemctl mask ssh.socket ssh.service"],
      ["sh", "-c", "command -v ufw >/dev/null && ufw --force disable"],
      ["systemctl", "daemon-reload"],
      ["systemctl", "enable", "--now", "aethyrwatch-metadata.service"],
      ["systemctl", "enable", "aethyrwatch-setup.service", "aethyrwatch-agent.service"],
      ["systemctl", "start", "--no-block", "aethyrwatch-agent.service"],
    ]
  })}\n"
}

resource "vultr_firewall_group" "test" {
  description = local.label
}

# Everybody, as on a real server: the licence then wants the source public, and the image names the public commit it is from.
resource "vultr_firewall_rule" "game" {
  for_each = var.ports

  firewall_group_id = vultr_firewall_group.test.id
  protocol          = each.value.protocol
  ip_type           = "v4"
  subnet            = "0.0.0.0"
  subnet_size       = 0
  port              = each.value.port
  notes             = each.key
}

resource "vultr_block_storage" "boot" {
  label      = "${local.label}-boot"
  region     = local.region
  size_gb    = 30
  block_type = "high_perf" # the only bootable type
  bootable   = true
  os_id      = local.ubuntu

  lifecycle {
    ignore_changes       = [os_id, size_gb, attached_to_instance]
    replace_triggered_by = [terraform_data.machine]
  }
}

# Another version is another machine.
resource "terraform_data" "machine" {
  input = { image = var.server.image, signup_code = var.server.signup_code, players = var.server.players }
}

# Vultr refuses to delete a boot disk while its instance is still going, and says "gone" of the instance a little early.
resource "terraform_data" "pause" {
  input = vultr_block_storage.boot.id
  provisioner "local-exec" {
    when    = destroy
    command = "sleep 60"
  }
  lifecycle {
    replace_triggered_by = [terraform_data.machine]
  }
}

resource "vultr_instance" "test" {
  label             = local.label
  hostname          = local.label
  region            = local.region
  plan              = "vx1-c-4c-8g" # $0.08 an hour
  os_id             = local.ubuntu
  firewall_group_id = vultr_firewall_group.test.id
  user_data         = local.cloud_config
  enable_ipv6       = false
  activation_email  = false
  tags              = ["aethyrwatch", "test"]

  block_devices {
    block_id = vultr_block_storage.boot.id
    bootable = true
  }

  # The rules first: a group without rules lets everything in.
  depends_on = [vultr_firewall_rule.game, terraform_data.pause]

  lifecycle {
    ignore_changes       = [user_data, os_id, hostname]
    replace_triggered_by = [terraform_data.machine]
  }
}

resource "cloudflare_dns_record" "test" {
  zone_id = var.zone_id
  name    = "test.${var.domain}"
  type    = "A"
  content = vultr_instance.test.main_ip
  proxied = false
  ttl     = 60
  comment = "Test server, managed by infra/servers"
}
