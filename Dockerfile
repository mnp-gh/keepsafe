FROM --platform=$BUILDPLATFORM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o /keepsafe ./cmd/keepsafe
RUN mkdir /data && chmod 700 /data

FROM --platform=linux/arm64 gcr.io/distroless/static-debian12:nonroot
COPY --from=build /keepsafe /keepsafe
COPY --from=build --chown=65532:65532 /data /data
# The only volume: config.json, tsnet state, key-check, sealed Telegram session.
VOLUME /data
ENTRYPOINT ["/keepsafe"]
CMD ["serve", "/data/config.json"]
