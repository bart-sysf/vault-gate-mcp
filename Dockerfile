FROM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/vault-gate-mcp ./cmd/vault-gate-mcp \
 && mkdir -p /out/data \
 && chown 65532:65532 /out/data

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source="https://github.com/bart-sysf/vault-gate-mcp" \
      org.opencontainers.image.description="MCP server for an Obsidian vault in S3-compatible storage" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/vault-gate-mcp /vault-gate-mcp
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/vault-gate-mcp"]
CMD ["--config", "/config/config.yaml"]
