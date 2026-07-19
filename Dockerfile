FROM golang:1.26-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/hound ./cmd/hound

FROM alpine:3.22

RUN addgroup -S hound && adduser -S -G hound hound
WORKDIR /var/lib/hound
RUN mkdir -p /var/lib/hound/data && chown -R hound:hound /var/lib/hound
COPY --from=builder /out/hound /usr/local/bin/hound
USER hound
EXPOSE 17890
ENTRYPOINT ["/usr/local/bin/hound"]
CMD ["-config", "/etc/hound/hound.toml"]
