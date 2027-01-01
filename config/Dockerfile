# Ownbook as a container, for servers and NAS systems that run containers.
# Build it from the project's folder:
#   docker build -f config/Dockerfile -t ownbook .
# Use it with config/compose.yaml.
FROM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=0.0.0
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/bclml/ownbook/src/update.Version=$VERSION" -o /ownbook ./src/cmd/ownbook

FROM debian:trixie-slim
RUN apt-get update -q && apt-get install -qy --no-install-recommends ca-certificates ffmpeg poppler-utils smartmontools tesseract-ocr tor && rm -rf /var/lib/apt/lists/*
COPY --from=build /ownbook /usr/local/bin/ownbook
RUN useradd --uid 1000 --create-home --home-dir /data ownbook
USER ownbook
VOLUME /data
ENTRYPOINT ["ownbook", "run", "-container", "-home", "/data"]
