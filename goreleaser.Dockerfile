FROM alpine:3.21 AS certs
RUN apk add --no-cache ca-certificates
RUN mkdir -p /app/logs /app/sessions && chown -R 65532:65532 /app/logs /app/sessions

FROM scratch
WORKDIR /app
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chown=65532:65532 ${TARGETOS}/${TARGETARCH}/fsb /app/fsb
COPY --from=certs --chown=65532:65532 /app/logs /app/logs
COPY --from=certs --chown=65532:65532 /app/sessions /app/sessions
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["/app/fsb", "healthcheck"]
ENTRYPOINT ["/app/fsb", "run"]
