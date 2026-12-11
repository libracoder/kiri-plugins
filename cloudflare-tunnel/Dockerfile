FROM scratch
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY cloudflared /usr/local/bin/cloudflared
COPY connector /usr/local/bin/kiri-cloudflare
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/kiri-cloudflare"]
