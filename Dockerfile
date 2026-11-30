# syntax=docker/dockerfile:1
# A static Go binary on Alpine with smartmontools. Cross-compiled on the build host for each target platform.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod ./
COPY main.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/nas-agent .

FROM alpine:3.22
ARG VERSION=dev
RUN apk add --no-cache smartmontools && rm -rf /var/cache/apk/*
COPY --from=build /out/nas-agent /usr/local/bin/nas-agent
LABEL org.opencontainers.image.title="nas-agent" \
      org.opencontainers.image.description="Read-only NAS metrics API for Synology DSM and TerraMaster TOS, compatible with the Unraid Management Agent's /api/v1" \
      org.opencontainers.image.source="https://github.com/F3NN3X/nas-agent" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"
EXPOSE 8043
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["nas-agent", "healthcheck"]
ENTRYPOINT ["nas-agent"]
