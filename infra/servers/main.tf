locals {
  # Who may reach the game's ports. false: only the addresses in OTF's variable tester_cidrs, and with none there, nobody.
  # The licence makes a server public as soon as somebody from outside the owner's household can reach it, and then its source must
  # be public. So this becomes true after the repository is public, not before: infra/bootstrap/README.md, "Going public".
  public = true

  # One entry is one region. Add one, merge it to main, and approve the plan in OTF.
  servers = {
    chicago = {
      region = "ord"
      plan   = "vx1-c-8c-16g" # 8 dedicated vCPUs, 16 GB. A new size is this one line; see README.md, "Change the size".
      host   = "play"         # play.aethyrwatch.gg

      # Full matches per physical core (2 vCPUs); the server refuses more. Set it with the plan. From load tests on Vultr:
      #   vx1-c-8c-16g    1.5  ->  6 matches: smooth; at 8, over 1% of the ticks were skipped at the end of a run
      #   vx1-c-16c-32g   1.25 -> 10 matches: smooth, 0.09%; 12 is near the limit (0.40%), 16 is too many (2.24%). max_ram = 28
      matches_per_core = 1.5

      generation = 3 # one more makes a new machine: the accounts stay, and players are cut off for a few minutes
    }
  }
}

module "server" {
  source   = "./modules/server"
  for_each = local.servers

  name       = each.key
  region     = each.value.region
  plan       = each.value.plan
  host       = each.value.host
  state_size = try(each.value.state_size, 20)
  max_ram    = try(each.value.max_ram, 12)
  generation = try(each.value.generation, 1)

  matches_per_core = try(each.value.matches_per_core, null)
  record_inputs    = try(each.value.record_inputs, false)

  allowed_cidrs    = local.public ? ["0.0.0.0/0"] : var.tester_cidrs
  domain           = var.domain
  zone_id          = var.zone_id
  panel_token      = var.panel_tokens[each.key]
  telemetry_token  = lookup(var.telemetry_tokens, each.key, "")
  backup_recipient = var.backup_recipient
  r2_host          = var.r2_host
  release          = var.release
  image_keys       = var.image_keys
  registry_login   = { username = var.registry_username, token = var.registry_token }
  pack_access_key  = var.pack_access_key
  pack_secret_key  = var.pack_secret_key
}
