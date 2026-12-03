# fujinet-uci-relay: small image (no shell, no OS), runs as a non-root user.
#   docker build -t fujinet-uci-relay .
#   docker run -d --restart unless-stopped -p 8081:8081 fujinet-uci-relay
FROM golang:alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod relay.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fujinet-uci-relay .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /fujinet-uci-relay /fujinet-uci-relay
USER 65532:65532
EXPOSE 8081
ENTRYPOINT ["/fujinet-uci-relay"]
