FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The browser's encryption, which the web app bundles.
RUN GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/public/keepsafe.wasm ./cmd/keepsafe-wasm \
 && cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/src/crypto/

FROM --platform=$BUILDPLATFORM node:26.15.1-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS web
WORKDIR /web
# Node's bundled corepack can't run pnpm 12; it checks pnpm against the hash in package.json.
RUN npm install -g corepack@0.37.0 && corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY --from=source /src/web ./
RUN pnpm exec vite build

FROM source AS build
ARG TARGETARCH
COPY --from=web /web/dist web/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /keepsafe ./cmd/keepsafe
RUN mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /keepsafe /keepsafe
# COPY makes the target 755 whatever the source; the Gateway refuses that.
COPY --from=build --chown=65532:65532 --chmod=700 /data /data
# The only volume: config.json, key-check, sealed Telegram session.
VOLUME /data
ENTRYPOINT ["/keepsafe"]
CMD ["serve", "/data/config.json"]
