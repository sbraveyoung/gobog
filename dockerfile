FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /gobog ./src

FROM alpine:3.21
LABEL maintainer="sbraveyoung <sbraveyoung@gmail.com>"
WORKDIR /app
COPY --from=builder /gobog /app/gobog
COPY conf ./conf
COPY themes ./themes

CMD ["/app/gobog", "-config", "conf/config.toml"]
