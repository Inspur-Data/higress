FROM golang:1.22-alpine AS builder
WORKDIR /app
COPY main.go .
RUN go build -ldflags="-s -w" -o fallback-server main.go

FROM alpine:latest
WORKDIR /app
COPY --from=builder /app/fallback-server .
EXPOSE 8080
USER nobody
CMD ["./fallback-server"]