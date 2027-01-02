# A server for a few hours, to try an OpenWatch version with the real launcher before it is merged. scripts/test-server sets this
# variable in OTF and takes it away again; nobody edits it here. It is a part of this root because OTF has the cloud's keys only once.
variable "test_server" {
  description = "scripts/test-server sets it; null: there is none"
  type = object({
    image       = string # ghcr.io/...:test-<commit>
    signup_code = string # without it nobody can make an account there
    players     = number # to start a match, all together; 0: full teams
    until       = string # when the job test-server-end in the cluster deletes it
  })
  default = null
  validation {
    condition = var.test_server == null ? true : (can(regex("^ghcr\\.io/[a-z0-9-]+/aethyrwatch-server:test-[0-9a-f]{40}$", var.test_server.image)) &&
      can(regex("^[a-z0-9-]{12,40}$", var.test_server.signup_code)) &&
    var.test_server.players >= 0 && var.test_server.players <= 64 && floor(var.test_server.players) == var.test_server.players && can(formatdate("YYYY", var.test_server.until)))
    error_message = "Use scripts/test-server: it sets the image, a sign-up code, the number of players and the end."
  }
  validation {
    condition     = var.test_server == null || nonsensitive(contains(keys(var.panel_tokens), "test"))
    error_message = "The test server needs a token. Once: add a server with the name test in the panel, tick that it is a test server, and put its token into OTF's variable panel_tokens."
  }
}

module "test" {
  source = "./modules/test"
  count  = var.test_server == null ? 0 : 1

  server           = var.test_server
  ports            = one(distinct([for s in module.server : s.ports]))
  domain           = var.domain
  zone_id          = var.zone_id
  panel_token      = var.panel_tokens["test"]
  agent            = { version = var.release.agent_version, sha256 = var.release.agent_sha256 }
  image_keys       = var.image_keys
  backup_recipient = var.backup_recipient
  r2_host          = var.r2_host
  registry_login   = { username = var.registry_username, token = var.registry_token }
  pack_access_key  = var.pack_access_key
  pack_secret_key  = var.pack_secret_key
}
