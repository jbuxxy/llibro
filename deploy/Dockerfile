# syntax=docker/dockerfile:1
# llibro: web (bun) → binary (go) → scratch. The final image holds only the
# static binary, CA certificates and an empty /config.

FROM --platform=$BUILDPLATFORM oven/bun:1.3-alpine AS web
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

# A static ffmpeg/ffprobe with only what audiobook processing needs: read
# mp3/m4a/m4b/flac/ogg/opus/wav, write AAC in an .m4b, copy cover art and
# chapters. Built with SIMD and -O2: decoding and AAC encoding run several
# times faster than a size-optimized build, for a few extra MB. Source verified by its release
# signature (FFmpeg key FCF986EA15E6E293A5644F10B4322F04D67658D8) when pinned.
FROM alpine:3.24 AS ffmpeg
ARG FFMPEG_VERSION=9.0.2
ARG FFMPEG_SHA256=8c3850283eb25fa026482078a04051e0be17347b09ef81a0849bec15a96e002e
RUN apk add --no-cache build-base curl xz nasm
WORKDIR /src
RUN curl -fsSLo ffmpeg.tar.xz https://ffmpeg.org/releases/ffmpeg-${FFMPEG_VERSION}.tar.xz \
 && echo "${FFMPEG_SHA256}  ffmpeg.tar.xz" | sha256sum -c - \
 && tar xf ffmpeg.tar.xz --strip-components=1
RUN ./configure \
      --prefix=/out --enable-static --disable-shared --pkg-config-flags=--static \
      --extra-ldflags=-static \
      --disable-everything --disable-autodetect --disable-network --disable-doc \
      --disable-debug --disable-ffplay --disable-avdevice --disable-swscale \
      --enable-ffmpeg --enable-ffprobe --enable-swresample \
      --enable-protocol=file,pipe \
      --enable-demuxer=mov,mp3,aac,flac,ogg,wav,matroska,concat,ffmetadata,image2,mjpeg,jpeg_pipe,png_pipe \
      --enable-muxer=mp4,ipod,ffmetadata,image2,null \
      --enable-decoder=aac,aac_latm,alac,mp3,mp3float,flac,vorbis,opus,pcm_s16le,pcm_s24le,pcm_f32le,mjpeg,png \
      --enable-encoder=aac \
      --enable-parser=aac,aac_latm,mpegaudio,flac,vorbis,opus,mjpeg,png \
      --enable-bsf=aac_adtstoasc \
      --enable-filter=aresample,aformat,anull,concat,atrim,asetpts,abuffer,abuffersink \
 && make -j"$(nproc)" && make install && strip /out/bin/ffmpeg /out/bin/ffprobe

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/llibro ./cmd/llibro \
 && mkdir -p /out/config /out/tmp && chmod 1777 /out/tmp

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/llibro /llibro
COPY --from=ffmpeg /out/bin/ffmpeg /out/bin/ffprobe /usr/local/bin/
COPY --from=build /out/config /config
COPY --from=build /out/tmp /tmp
COPY LICENSE /LICENSE
ENV CONFIG_DIR=/config PORT=3040 PATH=/usr/local/bin
EXPOSE 3040
VOLUME ["/config"]
HEALTHCHECK --interval=30s --timeout=10s --start-period=20s CMD ["/llibro", "health"]
ENTRYPOINT ["/llibro"]
