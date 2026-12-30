# Build from the repository root; sibling identity replacements remain available.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
ARG TARGETARCH
WORKDIR /src/dsp
COPY dsp/go.mod dsp/go.sum ./
COPY identity/ /src/identity/
# Tagged tests need only sibling module metadata during dependency download.
COPY ssp/go.mod /src/ssp/go.mod
COPY dmp/go.mod /src/dmp/go.mod
RUN GOWORK=off go mod download
COPY dsp/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOWORK=off go build -trimpath -buildvcs=false -ldflags=-buildid= -o /dsp ./cmd/dsp

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS runtime
# Alpine 3.25 publishes one BusyBox revision for both runtime architectures.
RUN case "$(apk --print-arch)" in \
      x86_64|aarch64) bb=1.38.0-r13 ;; \
      *) echo "Unreviewed Alpine architecture" >&2; exit 1 ;; \
    esac && apk add --no-cache --upgrade \
    "busybox=$bb" "busybox-binsh=$bb" "ssl_client=$bb" \
    libcrypto3=3.5.10-r0 libssl3=3.5.10-r0
ARG VCS_REF
LABEL org.opencontainers.image.revision=$VCS_REF
COPY --from=builder /dsp /dsp
# Only DSP writes the asset store; SSP shares GID 10001 for immutable reads.
# A fresh named volume inherits this directory's ownership from the image.
RUN mkdir -p /var/openads/assets/dsp-write \
    && chown 10001:10001 /var/openads/assets/dsp-write \
    && chmod 0750 /var/openads/assets/dsp-write
EXPOSE 8081
USER 10001:10001
ENTRYPOINT ["/dsp"]

# Air is a development dependency only.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS dev
RUN go install github.com/air-verse/air@v1.52.3
WORKDIR /src
EXPOSE 8081
ENTRYPOINT ["air"]
