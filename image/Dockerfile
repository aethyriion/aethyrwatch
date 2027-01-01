# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# The OpenWatch server from server/, unchanged. The build context is server/:
#
#   docker build -f image/Dockerfile --build-arg OW_COMMIT=... --build-arg OW_RELEASE=... --build-arg SOURCE_URL=... server
#
# It makes the same image as server/docker/Dockerfile, with four additions: the release in the program (upstream stamps only the
# commit, and launchers compare the release), the source address that the licence asks for, the label the panel and the agent
# read (scripts/release label), and the licences of the Go modules. scripts/import-openwatch says when upstream changes its Dockerfile: compare the two then.

FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG OW_COMMIT
ARG OW_RELEASE
RUN test -n "$OW_COMMIT" && test -n "$OW_RELEASE" \
	&& CGO_ENABLED=0 go build -trimpath -tags owgcclock \
	-ldflags "-s -w -checklinkname=0 -X openwatch/internal/version.Commit=${OW_COMMIT} -X openwatch/internal/version.Release=${OW_RELEASE}" \
	-o /out/OpenWatchServer ./cmd/openwatch \
	&& mkdir -p /out/app /out/config/local /out/config/profiles /out/config/logs /out/config/addons \
	&& chown -R 65532:65532 /out/app /out/config
# The licences of every Go module in the program, and of Go itself. A module without one stops the build.
RUN mkdir -p /out/licenses && cp "$(go env GOROOT)/LICENSE" /out/licenses/go-LICENSE \
	&& go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' -tags owgcclock ./cmd/openwatch | sort -u >/tmp/modules \
	&& while read -r name dir; do \
		(cd "$dir" && find . -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' -o -iname 'patents*' \) ! -name '*.go' >/tmp/found \
			&& test -s /tmp/found && mkdir -p "/out/licenses/$name" && xargs -d '\n' cp --parents -t "/out/licenses/$name" </tmp/found) || { echo "no licence in $name" >&2; exit 1; }; \
	done </tmp/modules

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build --chown=65532:65532 /out/app /app
COPY --from=build /out/OpenWatchServer /app/OpenWatchServer
COPY --from=build --chown=65532:65532 /out/config /config
COPY data /app/data
COPY LICENSE NOTICE REUSE.toml /app/
COPY LICENSES /app/LICENSES
COPY --from=build /out/licenses /licenses
WORKDIR /app
USER 65532:65532
VOLUME ["/config"]
ARG SOURCE_URL
ENV TZ=Etc/UTC \
	OPENWATCH_CONFIG_DIR=/config \
	SOURCE_URL=${SOURCE_URL}
ENTRYPOINT ["/app/OpenWatchServer", "__docker-entry"]
