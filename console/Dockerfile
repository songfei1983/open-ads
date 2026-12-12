# Build from the repository root; sibling identity replacements remain available.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder
ARG TARGETARCH
WORKDIR /src/console
COPY console/go.mod ./
COPY identity/ /src/identity/
RUN GOWORK=off go mod download
COPY console/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOWORK=off go build -trimpath -buildvcs=false -ldflags=-buildid= -o /console .

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime
# The upstream image predates these fixes; keep both the base and patch versions explicit.
RUN apk add --no-cache --upgrade \
    busybox=1.37.0-r32 busybox-binsh=1.37.0-r32 ssl_client=1.37.0-r32 \
    libcrypto3=3.5.10-r0 libssl3=3.5.10-r0
ARG VCS_REF
LABEL org.opencontainers.image.revision=$VCS_REF
COPY --from=builder /console /console
COPY console/web /app/web
ENV CONSOLE_WEB_DIR=/app/web
WORKDIR /app
EXPOSE 8083
# Static UI files and the executable stay root-owned and read-only to the service.
USER 10004:10004
ENTRYPOINT ["/console"]
