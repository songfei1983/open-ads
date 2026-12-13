# Build from the repository root; sibling identity replacements remain available.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder
ARG TARGETARCH
WORKDIR /src/ssp
COPY ssp/go.mod ssp/go.sum ./
COPY identity/ /src/identity/
COPY pgstore/ /src/pgstore/
RUN GOWORK=off go mod download
COPY ssp/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOWORK=off go build -trimpath -buildvcs=false -ldflags=-buildid= -o /ssp ./cmd/ssp

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime
# The upstream image predates these fixes; keep both the base and patch versions explicit.
RUN apk add --no-cache --upgrade \
    busybox=1.37.0-r32 busybox-binsh=1.37.0-r32 ssl_client=1.37.0-r32 \
    libcrypto3=3.5.10-r0 libssl3=3.5.10-r0
ARG VCS_REF
LABEL org.opencontainers.image.revision=$VCS_REF
COPY --from=builder /ssp /ssp
EXPOSE 8080
# DSP-owned assets are group-readable; deployments still mount them read-only.
USER 10002:10001
ENTRYPOINT ["/ssp"]

# Air is a development dependency only.
FROM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS dev
RUN go install github.com/air-verse/air@v1.52.3
WORKDIR /src
EXPOSE 8080
ENTRYPOINT ["air"]
