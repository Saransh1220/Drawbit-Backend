# syntax=docker/dockerfile:1.7

# Build stage
FROM golang:1.27.5-alpine AS builder

WORKDIR /app

RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    mkdir -p /out && \
    CGO_ENABLED=0 GOOS=linux go build -o /out/server ./cmd/server && \
    CGO_ENABLED=0 GOOS=linux go build -o /out/migrate ./cmd/migrate && \
    CGO_ENABLED=0 GOOS=linux go build -o /out/catalog-cli ./cmd/catalog

# Final stage
FROM alpine:3.22

RUN apk --no-cache add ca-certificates

WORKDIR /root/

COPY --from=builder /out/server ./server
COPY --from=builder /out/migrate ./migrate
COPY --from=builder /out/catalog-cli ./catalog-cli
COPY --from=builder /app/db/migrations ./db/migrations
COPY --from=builder /app/catalog/components ./catalog/components
COPY start.sh ./start.sh
RUN sed -i 's/\r$//' ./start.sh && chmod +x ./start.sh

EXPOSE 8080

CMD ["./server"]
