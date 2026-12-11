ARG GO_VERSION=1.27.3
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /double ./cmd/double

FROM alpine:3.23
RUN apk add --no-cache ca-certificates
COPY --from=build /double /usr/local/bin/double
USER 65532:65532
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/double"]
CMD ["-config", "/run/secrets/service.json", "-exits", "/run/secrets/exits.json"]
