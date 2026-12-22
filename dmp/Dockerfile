# Build from the repository root; sibling identity replacements remain available.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
ARG TARGETARCH
WORKDIR /src/dmp
COPY dmp/go.mod dmp/go.sum ./
COPY identity/ /src/identity/
RUN GOWORK=off go mod download
COPY dmp/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOWORK=off go build -trimpath -buildvcs=false -ldflags=-buildid= -o /dmp ./cmd/dmp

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
COPY --from=builder /dmp /dmp
EXPOSE 8082
USER 10003:10003
ENTRYPOINT ["/dmp"]

# Air is a development dependency only.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS dev
RUN go install github.com/air-verse/air@v1.52.3
WORKDIR /src
EXPOSE 8082
ENTRYPOINT ["air"]
