FROM golang:1.23-alpine AS builder
WORKDIR /src

COPY go.mod ./
COPY . .
RUN go mod tidy
RUN go test -v ./...
RUN CGO_ENABLED=0 GOOS=linux go build -o /app/slotmatrix-api ./cmd/server

FROM alpine:3.21
WORKDIR /app
RUN apk add --no-cache tzdata ca-certificates
COPY --from=builder /app/slotmatrix-api /app/slotmatrix-api
EXPOSE 8085
CMD ["/app/slotmatrix-api"]
