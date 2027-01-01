data "cloudflare_zone" "this" {
  filter = { name = var.domain }
}

locals {
  # Every name here needs a route in cluster/cloudflared/config.yaml.
  hosts = toset(["auth", "panel", "otf", "grafana", "metrics", "ingest"])
}

resource "random_bytes" "tunnel" {
  length = 32
}

# The routes are in the cluster's own files, so config_src is local.
resource "cloudflare_zero_trust_tunnel_cloudflared" "this" {
  account_id    = var.cloudflare_account_id
  name          = "aethyrwatch"
  config_src    = "local"
  tunnel_secret = random_bytes.tunnel.base64
}

resource "cloudflare_dns_record" "tunnel" {
  for_each = local.hosts

  zone_id = data.cloudflare_zone.this.zone_id
  name    = "${each.key}.${var.domain}"
  type    = "CNAME"
  content = "${cloudflare_zero_trust_tunnel_cloudflared.this.id}.cfargotunnel.com"
  proxied = true
  ttl     = 1
  comment = "Tunnel aethyrwatch, managed by infra/bootstrap/cloud"
}

# OTF must never plan a pull request: a stranger's plan would run code next to the Vultr key. OTF hears of pull requests only
# through GitHub's webhook, whose event is in this header. So everything but a push stops here, before OTF, whatever its
# settings say. A fork's push goes to the fork's webhooks, never to this one. See cluster/otf/README.md.
resource "cloudflare_ruleset" "firewall" {
  zone_id     = data.cloudflare_zone.this.zone_id
  name        = "aethyrwatch"
  description = "Custom rules, managed by infra/bootstrap/cloud"
  kind        = "zone"
  phase       = "http_request_firewall_custom"

  rules = [{
    ref         = "otf_push_only"
    description = "OTF hears of pushes only, never of pull requests"
    action      = "block"
    enabled     = true
    expression  = "http.host eq \"otf.${var.domain}\" and any(http.request.headers[\"x-github-event\"][*] ne \"push\")"
  }]
}

# --- R2. The keys are made by hand, one per bucket: see README.md. ---

resource "cloudflare_r2_bucket" "backups" {
  account_id = var.cloudflare_account_id
  name       = "aethyrwatch-backups"
  location   = "enam"
  lifecycle {
    prevent_destroy = true
  }
}

# Apart from the game servers' backups, because these copies hold what OTF keeps in its database as plain text: the cloud keys. The
# panel has a key for the other bucket, and must not reach this one.
resource "cloudflare_r2_bucket" "postgres" {
  account_id = var.cloudflare_account_id
  name       = "aethyrwatch-postgres"
  location   = "enam"
  lifecycle {
    prevent_destroy = true
  }
}

resource "cloudflare_r2_bucket" "pack" {
  account_id = var.cloudflare_account_id
  name       = "aethyrwatch-pack"
  location   = "enam"
  lifecycle {
    prevent_destroy = true
  }
}

resource "cloudflare_r2_bucket_lifecycle" "backups" {
  account_id  = var.cloudflare_account_id
  bucket_name = cloudflare_r2_bucket.backups.name
  rules = [
    {
      id         = "game-server-backups"
      enabled    = true
      conditions = { prefix = "servers/" }
      delete_objects_transition = {
        # The public page promises 90 days. R2 can take a day to delete, and a backup can arrive a day late.
        condition = { type = "Age", max_age = 88 * 86400 }
      }
    },
    {
      id         = "broken-uploads"
      enabled    = true
      conditions = { prefix = "" }
      abort_multipart_uploads_transition = {
        condition = { type = "Age", max_age = 7 * 86400 }
      }
    },
  ]
}

# A lock: nobody can delete or overwrite a copy that is younger than this, whatever key they hold. Changing the lock takes the
# bootstrap token, which is not kept anywhere. It ends well before the copies expire, so they still go in time.
resource "cloudflare_r2_bucket_lock" "backups" {
  account_id  = var.cloudflare_account_id
  bucket_name = cloudflare_r2_bucket.backups.name
  rules = [{
    id        = "game-server-backups"
    enabled   = true
    prefix    = "servers/"
    condition = { type = "Age", max_age_seconds = 30 * 86400 }
  }]
}

# The continuous archive (pg/) cannot be locked: barman writes backup.info twice for each copy, and PostgreSQL sends a log file
# again when it did not hear that it arrived. Refused once, it would try for ever, and fill the volume. The nightly dumps can.
resource "cloudflare_r2_bucket_lock" "postgres" {
  account_id  = var.cloudflare_account_id
  bucket_name = cloudflare_r2_bucket.postgres.name
  rules = [{
    id        = "dumps"
    enabled   = true
    prefix    = "dumps/"
    condition = { type = "Age", max_age_seconds = 12 * 86400 }
  }]
}

resource "cloudflare_r2_bucket_lifecycle" "postgres" {
  account_id  = var.cloudflare_account_id
  bucket_name = cloudflare_r2_bucket.postgres.name
  rules = [
    {
      id         = "dumps"
      enabled    = true
      conditions = { prefix = "dumps/" }
      delete_objects_transition = {
        condition = { type = "Age", max_age = 13 * 86400 } # with the day R2 may take: 14, as the archive
      }
    },
    {
      id         = "broken-uploads"
      enabled    = true
      conditions = { prefix = "" }
      abort_multipart_uploads_transition = {
        condition = { type = "Age", max_age = 7 * 86400 }
      }
    },
  ]
}
