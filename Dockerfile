FROM oven/bun:1 AS web
WORKDIR /web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ .
RUN bun run build

FROM golang:1.27 AS api
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist/ internal/webui/dist/
RUN CGO_ENABLED=0 go build -trimpath -o /sheafdoc ./cmd/sheafdoc

FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends poppler-utils ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=api /sheafdoc /usr/local/bin/sheafdoc
USER nobody
EXPOSE 8700
ENTRYPOINT ["sheafdoc"]
