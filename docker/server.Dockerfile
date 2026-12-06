# StavStore catalog server: static Go binary on distroless.
FROM golang:1.27.4-bookworm AS build
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/stavstore ./cmd/stavstore \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/stavstore /stavstore
COPY --from=build --chown=65532:65532 /out/data /data
ENV DATA_DIR=/data CATALOG_FILE=/catalog/apps.yaml LISTEN=:8080
VOLUME ["/data"]
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/stavstore"]
CMD ["serve"]
