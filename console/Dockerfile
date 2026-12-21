FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS ui
WORKDIR /ui
COPY console/ui/package*.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY console/ui/ ./
RUN npm run build

# Build from the repository root; sibling identity replacements remain available.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder
ARG TARGETARCH
WORKDIR /src/console
COPY console/go.mod ./
COPY identity/ /src/identity/
RUN GOWORK=off go mod download
COPY console/ ./
COPY --from=ui /ui/dist ./ui/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOWORK=off go build -tags consoleui -trimpath -buildvcs=false -ldflags=-buildid= -o /console .

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime
# Alpine 3.24 publishes different BusyBox revisions per runtime architecture.
RUN case "$(apk --print-arch)" in \
      x86_64) bb=1.37.0-r35 ;; \
      aarch64) bb=1.37.0-r32 ;; \
      *) echo "Unreviewed Alpine architecture" >&2; exit 1 ;; \
    esac && apk add --no-cache --upgrade \
    "busybox=$bb" "busybox-binsh=$bb" "ssl_client=$bb" \
    libcrypto3=3.5.10-r0 libssl3=3.5.10-r0
ARG VCS_REF
LABEL org.opencontainers.image.revision=$VCS_REF
COPY --from=builder /console /console
COPY console/runtime /app/web
ENV CONSOLE_WEB_DIR=/app/web
WORKDIR /app
EXPOSE 8083
# Static UI files and the executable stay root-owned and read-only to the service.
USER 10004:10004
ENTRYPOINT ["/console"]
