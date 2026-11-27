# Multi-stage pure-Go build for kubeport single-cluster binaries:
#   kpctl | kp-apiserver | kp-fileagent | kp-all-in-one | kp-operator-core | kp-operator-workload | kp-devbox-init
# Example: docker build --build-arg BIN=kp-apiserver -t ghcr.io/scclabs/kubeport/kp-apiserver:latest .
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG BIN=kp-all-in-one
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

WORKDIR /src
COPY apis/go.mod apis/go.sum ./apis/
COPY go.mod go.sum ./
RUN cd apis && go mod download && cd .. && go mod download

COPY . .
# Keep this list identical to LDFLAGS in the Makefile. A -X entry is dropped,
# silently, unless the binary reads the variable it names: kpctl, image-helper
# and (through pkg/operators.Run's startup log) the three operators read
# pkg/version, so they carry the stamp; apiserver.Version only reaches
# kp-apiserver, which reads it in cmd/kp-apiserver/main.go.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w \
      -X github.com/scclabs/kubeport/pkg/version.Version=${VERSION} \
      -X github.com/scclabs/kubeport/pkg/version.Commit=${COMMIT} \
      -X github.com/scclabs/kubeport/pkg/version.BuildDate=${BUILD_DATE} \
      -X github.com/scclabs/kubeport/apiserver.Version=${VERSION}" \
    -o /out/app ./cmd/${BIN}

FROM gcr.io/distroless/static:nonroot
ARG BIN=kp-all-in-one
COPY --from=builder /out/app /usr/local/bin/app
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/app"]
