FROM alpine:3 AS certs
FROM scratch
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY graft /graft
USER 65532:65532
ENTRYPOINT ["/graft"]
