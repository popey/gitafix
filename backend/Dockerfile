FROM golang:1.25-alpine AS builder

RUN apk add --no-cache gcc musl-dev sqlite-dev

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=1 go build -o bugswipe .

FROM alpine:3.19

RUN apk add --no-cache sqlite-libs ca-certificates

WORKDIR /app

COPY --from=builder /app/bugswipe .

RUN mkdir -p /app/data

ENV DATABASE_PATH=/app/data/bugswipe.db
ENV PORT=5015

EXPOSE 5015

CMD ["./bugswipe"]
