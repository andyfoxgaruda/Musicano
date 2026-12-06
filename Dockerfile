FROM --platform=$BUILDPLATFORM golang:1.25.12-bookworm AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/musicano ./cmd/musicano

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install --no-install-recommends -y ca-certificates curl ffmpeg tini \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /music /data \
    && chown 10001:10001 /data
COPY --from=build /out/musicano /usr/local/bin/musicano
ENV MUSICANO_DATA_PATH=/data MUSICANO_MUSIC_PATH=/music MUSICANO_LISTEN_HOST=0.0.0.0
USER 10001:10001
EXPOSE 4747
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s CMD curl -fsS "http://127.0.0.1:${MUSICANO_PORT:-4747}/healthz" || exit 1
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/musicano"]
