# Multi-stage pure-Go build for kubeport stateless gateway & CLI binaries:
#   kp-apiserver | kpctl | vmgw
# kp-apiserver embeds the console bundle built in the first stage; the other
# binaries simply compile against the same (unused) embedded assets.
# Example: docker build --build-arg BIN=kp-apiserver -t ghcr.io/scclabs/kubeport:latest .
FROM --platform=$BUILDPLATFORM oven/bun:1 AS web
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG BIN=kp-apiserver
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# The console bundle is generated, never committed; take it from the web stage.
COPY --from=web /src/web/dist ./web/dist
# Keep this list identical to LDFLAGS in the Makefile.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w \
      -X github.com/scclabs/kubeport/pkg/version.Version=${VERSION} \
      -X github.com/scclabs/kubeport/pkg/version.Commit=${COMMIT} \
      -X github.com/scclabs/kubeport/pkg/version.BuildDate=${BUILD_DATE} \
      -X github.com/scclabs/kubeport/apiserver.Version=${VERSION}" \
    -o /out/app ./cmd/${BIN}

FROM gcr.io/distroless/static:nonroot
LABEL org.opencontainers.image.source="https://github.com/scclabs/kubeport"
ARG BIN=kp-apiserver
COPY --from=builder /out/app /usr/local/bin/app
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/app"]
