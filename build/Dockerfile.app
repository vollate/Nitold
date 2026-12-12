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
COPY cmd/nitold ./cmd/nitold
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/nitold ./cmd/nitold
# Pre-own the mount points copied into fresh named volumes by the runtime.
RUN install -d -o 10001 -g 10001 /rootfs/cache /rootfs/scratch /rootfs/run/nitold-media /rootfs/run/nitold-plugin

FROM docker.io/library/debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates poppler-utils && rm -rf /var/lib/apt/lists/*
COPY --from=builder /rootfs/ /
COPY --from=builder /out/nitold /usr/local/bin/nitold
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/nitold"]
CMD ["serve"]
