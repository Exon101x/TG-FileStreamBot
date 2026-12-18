FROM alpine:3.21 AS certs
RUN apk add --no-cache ca-certificates

FROM scratch
WORKDIR /app
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY ${TARGETOS}/${TARGETARCH}/fsb /app/fsb
EXPOSE 8080
ENTRYPOINT ["/app/fsb", "run"]
