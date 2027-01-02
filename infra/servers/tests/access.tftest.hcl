# Who can reach a game server, and what a machine is given. Nothing real is asked: scripts/validate runs it.
mock_provider "vultr" {}
mock_provider "cloudflare" {}

variables {
  name             = "chicago"
  region           = "ord"
  plan             = "vx1-c-8c-16g"
  host             = "play"
  state_size       = 20
  max_ram          = 12
  generation       = 1
  matches_per_core = 1.5
  record_inputs    = false
  domain           = "example.org"
  zone_id          = "0123456789abcdef0123456789abcdef"
  panel_token      = "0123456789abcdef0123456789abcdef"
  telemetry_token  = ""
  backup_recipient = "age1example"
  r2_host          = "r2.example.org"
  pack_access_key  = "key"
  pack_secret_key  = "secret"
  image_keys       = ["AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="]
  registry_login   = { username = "", token = "" }
  allowed_cidrs    = []
  release = {
    image         = "ghcr.io/example/aethyrwatch-server@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    agent_version = "0.1.0"
    agent_sha256  = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
}

run "closed" {
  module { source = "./modules/server" }
  command = plan
  assert {
    condition     = length(vultr_firewall_rule.game) == 0 && vultr_firewall_rule.closed.subnet == "192.0.2.1" && vultr_firewall_rule.closed.subnet_size == 32
    error_message = "With no address allowed, the group must have its one rule that fits nobody, and no other."
  }
  assert {
    condition     = !contains(keys(local.files), "/etc/aethyrwatch/docker/config.json") && local.agent_image == "ghcr.io/example/aethyrwatch-agent"
    error_message = "A machine got a sign-in to the registry that does not exist."
  }
}

run "testers" {
  module { source = "./modules/server" }
  command = plan
  variables {
    allowed_cidrs  = ["203.0.113.7/32", "198.51.100.0/24"]
    registry_login = { username = "reader", token = "token" }
  }
  assert {
    condition     = length(vultr_firewall_rule.game) == 14 && alltrue([for r in vultr_firewall_rule.game : r.subnet_size >= 24])
    error_message = "Each of the 7 ports must be open to the 2 sources alone."
  }
  assert {
    condition     = nonsensitive(jsondecode(local.files["/etc/aethyrwatch/docker/config.json"].content).auths["ghcr.io"].auth) == base64encode("reader:token")
    error_message = "The sign-in to the registry is wrong."
  }
}

run "public" {
  module { source = "./modules/server" }
  command = plan
  variables {
    allowed_cidrs = ["0.0.0.0/0"]
  }
  assert {
    condition     = length(vultr_firewall_rule.game) == 7 && alltrue([for r in vultr_firewall_rule.game : r.subnet == "0.0.0.0" && r.subnet_size == 0])
    error_message = "All 7 ports must be open to everybody."
  }
}

# The root, with the values OTF gives it.
run "the_root" {
  command = plan
  variables {
    panel_tokens     = { chicago = "0123456789abcdef0123456789abcdef" }
    r2_host          = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
    backup_recipient = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
    tester_cidrs     = ["203.0.113.7/32"]
  }
}

run "wrong_addresses" {
  command = plan
  variables {
    panel_tokens     = { chicago = "0123456789abcdef0123456789abcdef" }
    r2_host          = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
    backup_recipient = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
    tester_cidrs     = ["0.0.0.0/0"]
  }
  expect_failures = [var.tester_cidrs]
}

run "telemetry" {
  module { source = "./modules/server" }
  command = plan
  variables {
    telemetry_token = "fedcba9876543210fedcba9876543210"
  }
  assert {
    condition     = nonsensitive(strcontains(local.files["/etc/aethyrwatch/telemetry.env"].content, "INGEST_TOKEN=fedcba")) && length([for path, f in local.files : path if nonsensitive(strcontains(f.content, "fedcba9876543210"))]) == 1
    error_message = "The token belongs in the one file that only root reads."
  }
  assert {
    condition     = nonsensitive(length(local.cloud_config)) < 60000
    error_message = "The machine's user data gets too large."
  }
}

# The server for a few hours: scripts/test-server.
run "no_test_server" {
  command = plan
  variables {
    panel_tokens     = { chicago = "0123456789abcdef0123456789abcdef" }
    r2_host          = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
    backup_recipient = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
  }
  assert {
    condition     = length(module.test) == 0
    error_message = "A test server costs money and is there only when somebody asks for it."
  }
}

run "test_server" {
  command = plan
  variables {
    panel_tokens     = { chicago = "0123456789abcdef0123456789abcdef", test = "fedcba9876543210fedcba9876543210" }
    r2_host          = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
    backup_recipient = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
    test_server = {
      image       = "ghcr.io/example/aethyrwatch-server:test-0123456789abcdef0123456789abcdef01234567"
      signup_code = "amber-fox-12345"
      players     = 2
      until       = "2027-01-02T12:00:00Z"
    }
  }
  assert {
    condition     = length(module.test) == 1
    error_message = "There is no test server."
  }
}

run "test_server_without_a_token" {
  command = plan
  variables {
    panel_tokens     = { chicago = "0123456789abcdef0123456789abcdef" }
    r2_host          = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
    backup_recipient = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
    test_server      = { image = "ghcr.io/example/aethyrwatch-server:test-0123456789abcdef0123456789abcdef01234567", signup_code = "amber-fox-12345", players = 2, until = "2027-01-02T12:00:00Z" }
  }
  expect_failures = [var.test_server]
}

run "what_a_test_server_is_given" {
  module { source = "./modules/test" }
  command = plan
  variables {
    ports       = { lobby = { protocol = "tcp", port = "13724" } }
    panel_token = "fedcba9876543210fedcba9876543210"
    agent       = { version = "0.1.0", sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" }
    server      = { image = "ghcr.io/example/aethyrwatch-server:test-0123456789abcdef0123456789abcdef01234567", signup_code = "amber-fox-12345", players = 2, until = "2027-01-02T12:00:00Z" }
  }
  assert {
    condition     = nonsensitive(jsondecode(local.files["/etc/aethyrwatch/agent.json"].content).server) == "test" && [for path, f in local.files : path if nonsensitive(strcontains(f.content, "fedcba9876543210"))] == ["/etc/aethyrwatch/panel-token"]
    error_message = "It must be the server \"test\" and no other, with its token in the one file that only root reads."
  }
  assert {
    condition     = nonsensitive(strcontains(local.files["/etc/aethyrwatch/setup.env"].content, "SIGNUP_CODE=amber-fox-12345\n") && strcontains(local.files["/etc/aethyrwatch/setup.env"].content, "AGENT_IMAGE=ghcr.io/example/aethyrwatch-agent:0.1.0\n"))
    error_message = "setup.sh needs the sign-up code, or nobody can make an account, and the agent, or nothing starts."
  }
  assert {
    condition     = nonsensitive(length(local.cloud_config)) < 60000
    error_message = "The machine's user data gets too large."
  }
}

run "test_server_by_hand" {
  command = plan
  variables {
    panel_tokens     = { chicago = "0123456789abcdef0123456789abcdef", test = "fedcba9876543210fedcba9876543210" }
    r2_host          = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
    backup_recipient = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
    test_server      = { image = "docker.io/somebody/else:latest", signup_code = "x", players = 2, until = "x" }
  }
  expect_failures = [var.test_server]
}
