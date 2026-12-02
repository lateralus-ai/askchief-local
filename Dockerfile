# Builds the same binary as the releases: static, no cgo. Cross-compiled on
# the build machine for each target platform (no emulation needed).
FROM --platform=$BUILDPLATFORM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /askchief-bridge ./cmd/askchief-bridge
RUN mkdir /config-dir

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /askchief-bridge /askchief-bridge
# A container never replaces its own binary: updates are a new image.
ENV ASKCHIEF_BRIDGE_RUNTIME=docker
# The configuration lives in a volume, owned by the image's user (a named
# volume starts with this ownership): the bridge saves its token there.
COPY --from=build --chown=65532:65532 /config-dir /config
VOLUME ["/config"]
ENTRYPOINT ["/askchief-bridge"]
CMD ["run", "-config", "/config/config.json"]
