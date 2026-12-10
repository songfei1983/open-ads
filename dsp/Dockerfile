# Build from the repository root; sibling identity replacements remain available.
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS builder
ARG TARGETARCH
WORKDIR /src/dsp
COPY dsp/go.mod dsp/go.sum ./
COPY identity/ /src/identity/
RUN GOWORK=off go mod download
COPY dsp/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOWORK=off go build -trimpath -buildvcs=false -ldflags=-buildid= -o /dsp ./cmd/dsp

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime
# The upstream image predates these fixes; keep both the base and patch versions explicit.
RUN apk add --no-cache --upgrade \
    busybox=1.37.0-r32 busybox-binsh=1.37.0-r32 ssl_client=1.37.0-r32 \
    libcrypto3=3.5.10-r0 libssl3=3.5.10-r0
ARG VCS_REF
LABEL org.opencontainers.image.revision=$VCS_REF
COPY --from=builder /dsp /dsp
EXPOSE 8081
ENTRYPOINT ["/dsp"]

# Air is a development dependency only.
FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS dev
RUN go install github.com/air-verse/air@v1.52.3
WORKDIR /src
EXPOSE 8081
ENTRYPOINT ["air"]
