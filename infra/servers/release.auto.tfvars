# What a NEW machine starts with: public facts. A running server takes new versions from the panel and ignores this.
release = {
  image         = "ghcr.io/aethyriion/aethyrwatch-server@sha256:ad92427f50b252f481bfe1a4a77a65528655336ebb99a10b460c5896eb23ba03" # v1.0.8, 0d6ce4e
  agent_version = "0.2.0"
  agent_sha256  = "8daac5ec16c1fcdaf6ba14300bf7d2f39e7ce915fdf99dcd339b276cce0add30"
}

# Who may sign the images of the game server: the key of the images workflow, and a spare whose private half is kept offline.
# A running machine keeps the keys it was made with.
image_keys = ["Yma2aBqqS6O7WspRLU9Ka7SDR4V40bzMCpYDBNVyVJI=", "Lil6l5bNmikktcB/U9+QMxp5h38l1zOntAq99lc7/+U="]
