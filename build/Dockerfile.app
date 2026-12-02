FROM docker.io/library/node:24-bookworm-slim AS web-builder
WORKDIR /src/web
RUN npm install -g pnpm@12.9.0
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/index.html web/tsconfig.json web/vite.config.ts ./
COPY web/src ./src
RUN pnpm run build

FROM docker.io/library/golang:1.24.13-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY migrations ./migrations
COPY internal ./internal
COPY web/embed.go ./web/
COPY --from=web-builder /src/web/dist ./web/dist
COPY cmd/quic-image ./cmd/quic-image
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/quic-image ./cmd/quic-image
# Pre-own the mount points copied into fresh named volumes by the runtime.
RUN install -d -o 10001 -g 10001 /rootfs/cache /rootfs/scratch /rootfs/run/qi-media /rootfs/run/qi-plugin

FROM scratch
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /rootfs/ /
COPY --from=builder /out/quic-image /usr/local/bin/quic-image
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/quic-image"]
CMD ["serve"]
