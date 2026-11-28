# Server image: a static binary (SQLite is pure Go, no cgo) on distroless.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY server ./server
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /kaiju-server ./cmd/kaiju-server
# distroless has no shell, so prepare the data directory here.
RUN mkdir /data-dir

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /kaiju-server /kaiju-server
# The server runs as the nonroot user: it must own /data, or the first start
# fails writing the crash log. A new named volume copies this ownership.
COPY --from=build --chown=nonroot:nonroot /data-dir /data
VOLUME /data
EXPOSE 7777 7778
ENTRYPOINT ["/kaiju-server", "-data-dir=/data", "-db=/data/chess.db"]
