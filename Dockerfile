# syntax=docker/dockerfile:1

# 1) Pano: statik Go binary, derleyen makinenin mimarisinde çapraz derlenir.
FROM --platform=$BUILDPLATFORM golang:1-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod ./
COPY *.go index.html ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/claude-quota-board .

# 2) Resmi Claude Code: npm'deki tek dosyalık (Node gerektirmeyen) platform paketi.
#    Giriş ve oturum yenilemeyi bu yapar; pano yalnızca limitleri okur.
FROM --platform=$BUILDPLATFORM node:22-slim AS claude
ARG TARGETARCH
ARG CLAUDE_CODE_VERSION=latest
RUN case "$TARGETARCH" in amd64) a=x64 ;; arm64) a=arm64 ;; *) echo "desteklenmeyen mimari: $TARGETARCH" >&2; exit 1 ;; esac \
 && cd /tmp && npm pack --silent "@anthropic-ai/claude-code-linux-$a@$CLAUDE_CODE_VERSION" \
 && tar -xzf anthropic-ai-claude-code-linux-*.tgz \
 && install -m 755 package/claude /claude

# 3) Çalıştırma: Debian slim ("script" sanal terminal için hazır gelir), root olmayan kullanıcı.
#    tini PID 1 olur ve kapanan alt süreçleri toplar (zombi kalmaz).
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tini \
 && rm -rf /var/lib/apt/lists/* \
 && mkdir -p /data && chown 65534:65534 /data
LABEL org.opencontainers.image.title="claude-quota-board" \
      org.opencontainers.image.description="Self-hosted dashboard for the 5-hour and weekly limits of multiple Claude subscriptions" \
      org.opencontainers.image.source="https://github.com/baristok/claude-quota-board" \
      org.opencontainers.image.licenses="MIT"
COPY --from=claude /claude /usr/local/bin/claude
COPY --from=build /out/claude-quota-board /usr/local/bin/claude-quota-board
USER 65534:65534
ENV DATA_DIR=/data LISTEN=:8080 TZ=Europe/Istanbul GOMEMLIMIT=24MiB DISABLE_AUTOUPDATER=1
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s --start-period=15s CMD ["/usr/local/bin/claude-quota-board", "-health"]
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/claude-quota-board"]
