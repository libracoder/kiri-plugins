FROM scratch
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chmod=0755 cloudflared /usr/local/bin/cloudflared
COPY --chmod=0755 connector /usr/local/bin/kiri-cloudflare
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/kiri-cloudflare"]
