# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# The panel: one program with the site in it. The build context is this folder, and repo is the repository's:
#
#   docker build --build-context repo=.. .
#
# The image has no shell, and there is no
# development mode in it: that needs the build tag dev.
FROM node:26-bookworm-slim@sha256:91800df00693b328158b9ed5ed77eb28d63afdba500fed37789eed57dc17e214 AS ui
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY ui ./
RUN npm run build
# The licences of all npm packages that took part, which are more than those in the site, and of the fonts.
RUN mkdir -p /licenses/npm /licenses/fonts && cp static/fonts/OFL-*.txt /licenses/fonts/ \
	&& cd node_modules && find . -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) ! -iname '*.js' ! -iname '*.ts' -exec cp --parents -t /licenses/npm {} +

FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/panel ./cmd/aethyrwatch-panel
# The licences of every Go module in the program, and of Go itself. A module without one stops the build.
RUN mkdir -p /out/licenses && cp "$(go env GOROOT)/LICENSE" /out/licenses/go-LICENSE \
	&& go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/aethyrwatch-panel | sort -u >/tmp/modules \
	&& while read -r name dir; do \
		(cd "$dir" && find . -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' -o -iname 'patents*' \) ! -name '*.go' >/tmp/found \
			&& test -s /tmp/found && mkdir -p "/out/licenses/$name" && xargs -d '\n' cp --parents -t "/out/licenses/$name" </tmp/found) || { echo "no licence in $name" >&2; exit 1; }; \
	done </tmp/modules

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/panel /panel
COPY --from=build /out/licenses /licenses
COPY --from=ui /licenses /licenses
COPY --from=repo LICENSE NOTICE /licenses/
USER 65532:65532
EXPOSE 8080 9090
ENTRYPOINT ["/panel"]
