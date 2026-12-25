# Multi-arch image (linux/amd64, linux/arm64, linux/arm/v7). The Go build
# cross-compiles on the build machine, so no emulation is needed.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
# No defaults here: one would win over the platform being built, and every image
# would hold the same program.
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN GOARM="${TARGETVARIANT#v}" CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -trimpath -ldflags="-s -w -X github.com/DrSeussFreak/BackTrackarr/internal/model.Version=${VERSION}" \
    -o /out/backtrackarr . && \
    mkdir -p /out/data

# distroless/static: ~2 MB, includes CA certs. BackTrackarr starts as root only
# to make /data its own, then runs as 65532 (or PUID/PGID) for good.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/backtrackarr /backtrackarr
COPY --from=build --chown=65532:65532 /out/data /data
ENV DATA_DIR=/data \
    LISTEN=:8787 \
    GOMEMLIMIT=72MiB \
    GOGC=50
EXPOSE 8787
VOLUME ["/data"]
HEALTHCHECK --interval=60s --timeout=5s --start-period=10s CMD ["/backtrackarr", "healthcheck"]
ENTRYPOINT ["/backtrackarr"]
