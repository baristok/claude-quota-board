# syntax=docker/dockerfile:1
# Derleme her zaman derleyen makinenin mimarisinde yapılır, hedef mimariye çapraz derlenir (hızlı çok mimarili imaj).
FROM --platform=$BUILDPLATFORM golang:1-alpine AS build
ARG TARGETOS TARGETARCH
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod ./
COPY *.go index.html ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/claude-quota-board . \
 && mkdir -p /out/data

# Çalıştırma: boş imaj (scratch) + tek binary, root olmayan kullanıcı
FROM scratch
LABEL org.opencontainers.image.title="claude-quota-board" \
      org.opencontainers.image.description="Self-hosted dashboard for the 5-hour and weekly limits of multiple Claude subscriptions" \
      org.opencontainers.image.source="https://github.com/baristok/claude-quota-board" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/claude-quota-board /claude-quota-board
COPY --from=build --chown=65534:65534 /out/data /data
USER 65534:65534
ENV DATA_DIR=/data LISTEN=:8080 TZ=Europe/Istanbul GOMEMLIMIT=24MiB
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s --start-period=10s CMD ["/claude-quota-board", "-health"]
ENTRYPOINT ["/claude-quota-board"]
