# syntax=docker/dockerfile:1
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/wids ./cmd/wids \
 && mkdir -p /out/data/blobs

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/wids /wids
# Evidence files live here; mount a volume on it. Owned by distroless nonroot (uid 65532).
COPY --from=build --chown=65532:65532 /out/data /data
ENV WIDS_BLOB_DIR=/data/blobs
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/wids"]
CMD ["serve"]
