FROM docker.io/library/node:24-bookworm-slim AS node
RUN npm install -g pnpm@12.9.0

FROM docker.io/library/golang:1.24.13-bookworm
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm && \
    ln -s ../lib/node_modules/pnpm/pnpm /usr/local/bin/pnpm

# Release URLs and SHA-512 hashes from the official Antigravity CLI manifests.
RUN set -eu; case "$(dpkg --print-architecture)" in \
    amd64) path=linux-x64/cli_linux_x64; hash=b14aeb6be86ba4111ed327e18c6b7b624bb17d34dbf9d72b9e3abb77af7caf1108a45fe6f480764f1e95adeb684bc4112642bc0ce4d5a7637a6eef74edf85e0a ;; \
    arm64) path=linux-arm/cli_linux_arm64; hash=dc0b974affde9623b159eec34d72fd48f0d220538a7fa60c68ff78615e65b732a3e02069f0c46c3c7d25493a19f9a6da6fe60dd71d35dc3eb1dc5718b747d446 ;; \
    *) echo 'Unsupported architecture' >&2; exit 1 ;; esac; \
    curl -fLsS --retry 3 "https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.25-4542227695927296/$path.tar.gz" -o /tmp/agy.tgz; \
    echo "$hash  /tmp/agy.tgz" | sha512sum -c -; \
    tar -xOzf /tmp/agy.tgz antigravity > /usr/local/bin/agy; chmod 755 /usr/local/bin/agy; \
    rm /tmp/agy.tgz; agy --version; pnpm --version

# Install both ends of ACP at build time; subagents don't need host binaries.
RUN ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx && \
    npm install -g acpx@0.24.0 pi-acp@0.0.36 @earendil-works/pi-coding-agent@1.10.0 && \
    npm cache clean --force && acpx --version && pi --version

# playwright-core uses the system browser selected by CHROME_BIN.
RUN apt-get update && apt-get install -y --no-install-recommends chromium neovim && \
    rm -rf /var/lib/apt/lists/*
ENV CHROME_BIN=/usr/bin/chromium EDITOR=nvim VISUAL=nvim
ENV HOME=/home/agent GOPATH=/home/agent/go
COPY entrypoint.sh /usr/local/bin/agy-entrypoint
ENTRYPOINT ["/bin/sh", "/usr/local/bin/agy-entrypoint"]
