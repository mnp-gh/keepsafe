FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The browser's encryption, which the web app bundles.
RUN GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/public/keepsafe.wasm ./cmd/keepsafe-wasm \
 && cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/src/crypto/

FROM --platform=$BUILDPLATFORM node:26.14.0-slim@sha256:0266f6c9d930c7e62881a56f737231ea23fc02b0e96703da0784a09032f71389 AS web
WORKDIR /web
# Node's bundled corepack can't run pnpm 12; it checks pnpm against the hash in package.json.
RUN npm install -g corepack@0.37.0 && corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY --from=source /src/web ./
RUN pnpm exec vite build

FROM source AS build
COPY --from=web /web/dist web/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o /keepsafe ./cmd/keepsafe
RUN mkdir /data

FROM --platform=linux/arm64 gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /keepsafe /keepsafe
# COPY makes the target 755 whatever the source; the Gateway refuses that.
COPY --from=build --chown=65532:65532 --chmod=700 /data /data
# The only volume: config.json, key-check, sealed Telegram session.
VOLUME /data
ENTRYPOINT ["/keepsafe"]
CMD ["serve", "/data/config.json"]
