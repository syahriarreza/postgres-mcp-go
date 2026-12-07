# syntax=docker/dockerfile:1

# Build stage: a static binary, no cgo.
FROM golang:1.27.4-alpine3.24 AS build
WORKDIR /src
# Use the Go in this image; do not download the toolchain named in go.mod.
ENV GOTOOLCHAIN=local CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/postgres-mcp-go ./cmd/postgres-mcp-go

# Runtime stage: distroless, no shell or package manager, runs as non-root.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/postgres-mcp-go /postgres-mcp-go
USER nonroot:nonroot
# The image is meant for servers, so it defaults to the HTTP transport.
# Set PGMCP_TRANSPORT=stdio and run with `docker run -i` for a local client.
ENV PGMCP_TRANSPORT=http \
    PGMCP_HTTP_ADDR=0.0.0.0:8080
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/postgres-mcp-go", "healthcheck"]
ENTRYPOINT ["/postgres-mcp-go"]
