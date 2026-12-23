FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33 AS ui
WORKDIR /ui
COPY console/ui/package*.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY console/ui/ ./
RUN npm run build

# Build from the repository root; sibling identity replacements remain available.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
ARG TARGETARCH
WORKDIR /src/console
COPY console/go.mod ./
COPY identity/ /src/identity/
RUN GOWORK=off go mod download
COPY console/ ./
COPY --from=ui /ui/dist ./ui/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOWORK=off go build -tags consoleui -trimpath -buildvcs=false -ldflags=-buildid= -o /console .

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS runtime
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
