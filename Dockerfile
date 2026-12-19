FROM --platform=$BUILDPLATFORM golang:1.25-alpine3.21 AS builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /app
RUN apk add --no-cache ca-certificates
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o /app/fsb -ldflags="-w -s" ./cmd/fsb
RUN mkdir -p /app/logs /app/sessions && chown -R 65532:65532 /app/logs /app/sessions /app/fsb

FROM scratch
WORKDIR /app
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder --chown=65532:65532 /app/fsb /app/fsb
COPY --from=builder --chown=65532:65532 /app/logs /app/logs
COPY --from=builder --chown=65532:65532 /app/sessions /app/sessions
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["/app/fsb", "healthcheck"]
ENTRYPOINT ["/app/fsb", "run"]
