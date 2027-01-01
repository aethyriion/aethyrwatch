# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# The agent's program, in an image only because a game server can fetch that with what it has: docker, and while our packages are
# private, one sign-in. Nothing runs in it. The build context is agent/, and repo is the repository's folder:
#
#   docker build -f image/agent.Dockerfile --build-arg VERSION=1.2.3 --build-context repo=. agent
FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION
RUN test -n "$VERSION" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/aethyrwatch-agent ./cmd/aethyrwatch-agent
# The licences of every Go module in the program, and of Go itself. A module without one stops the build.
RUN mkdir -p /out/licenses && cp "$(go env GOROOT)/LICENSE" /out/licenses/go-LICENSE \
	&& go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/aethyrwatch-agent | sort -u >/tmp/modules \
	&& while read -r name dir; do \
		(cd "$dir" && find . -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' -o -iname 'patents*' \) ! -name '*.go' >/tmp/found \
			&& test -s /tmp/found && mkdir -p "/out/licenses/$name" && xargs -d '\n' cp --parents -t "/out/licenses/$name" </tmp/found) || { echo "no licence in $name" >&2; exit 1; }; \
	done </tmp/modules

FROM scratch
COPY --from=build /out/aethyrwatch-agent /aethyrwatch-agent
COPY --from=build /out/licenses /licenses
COPY --from=repo LICENSE NOTICE /licenses/
