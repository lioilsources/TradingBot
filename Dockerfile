# One image with all Go services; compose picks the command.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/ ./cmd/api ./cmd/orchestrator ./cmd/fetch-news ./cmd/fetch-prices ./cmd/fetch-calendar ./cmd/tb

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 tb
COPY --from=build /out/ /usr/local/bin/
COPY config /app/config
WORKDIR /app
USER tb
ENV TB_CONFIG_DIR=/app/config
