# Builds the same binary as the releases: static, no cgo.
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /askchief-bridge ./cmd/askchief-bridge

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /askchief-bridge /askchief-bridge
# The configuration lives in a volume: the bridge saves its token there.
VOLUME ["/config"]
ENTRYPOINT ["/askchief-bridge", "--config", "/config/config.json"]
