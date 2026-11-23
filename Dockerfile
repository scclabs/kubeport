# Multi-stage image for every kubeport component.
#
# One Dockerfile, one binary per component. `--build-arg BIN=kp-apiserver` selects
# which; the Go stage compiles only that package, so an image build never pays
# for the rest. Splitting per component would mean one copy of this file per
# component drifting apart, which is exactly what a monorepo is for avoiding.
#
# Stage 1 builds the console once. It is only embedded in kp-apiserver, but building
# it here keeps `docker build` a single command rather than a Makefile dance
# that CI would have to replicate.

ARG GO_VERSION=1.26
ARG NODE_IMAGE=oven/bun:1.3-alpine

FROM ${NODE_IMAGE} AS web
WORKDIR /src/web
# Copy manifests first so a source-only change does not reinstall dependencies.
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

FROM golang:${GO_VERSION} AS build
ARG BIN=kp-apiserver
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux
# Both modules' manifests first: the root go.mod replaces
# github.com/scclabs/kubeport/apis with ./apis, so `go mod download` needs the
# API module's go.mod here too, or it fails before any source is copied.
COPY go.mod go.sum ./
COPY apis/go.mod apis/go.sum ./apis/
RUN go mod download && cd apis && go mod download
COPY . .
COPY --from=web /src/web/dist ./web/console/dist
# The console is compiled into kp-apiserver only; the tag is harmless elsewhere but
# skipped so the other binaries stay as small as their features allow.
RUN tags=""; if [ "$BIN" = "kp-apiserver" ]; then tags="-tags console"; fi; \
    go build $tags -trimpath \
      -ldflags "-s -w \
        -X github.com/scclabs/kubeport/pkg/version.Version=${VERSION} \
        -X github.com/scclabs/kubeport/pkg/version.Commit=${COMMIT} \
        -X github.com/scclabs/kubeport/pkg/version.BuildDate=${BUILD_DATE} \
        -X github.com/scclabs/kubeport/apiserver.Version=${VERSION}" \
      -o /out/component ./cmd/${BIN}

# distroless/static carries CA certificates and /etc/passwd for the nonroot
# user, and nothing else: no shell, no package manager, nothing to pivot to.
FROM gcr.io/distroless/static:nonroot
ARG BIN=kp-apiserver
LABEL org.opencontainers.image.title="kubeport ${BIN}" \
      org.opencontainers.image.source="https://github.com/scclabs/kubeport" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/component /usr/local/bin/component
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/component"]
