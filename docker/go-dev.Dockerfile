# Go toolchain for development and tests. Source is bind-mounted at /src.
FROM golang:1.27.4-bookworm
RUN apt-get update \
 && apt-get install -y --no-install-recommends openjdk-17-jdk-headless zip unzip \
 && rm -rf /var/lib/apt/lists/*
RUN mkdir -p /cache && chmod 1777 /cache
ENV GOFLAGS=-buildvcs=false CGO_ENABLED=0
WORKDIR /src/server
