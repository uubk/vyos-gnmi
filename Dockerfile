# syntax=docker/dockerfile:1

# The gateway, static, for the target platform.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" \
        -o /out/vyos-gnmi ./cmd/vyos-gnmi

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/vyos-gnmi /usr/local/bin/vyos-gnmi
ENTRYPOINT ["/usr/local/bin/vyos-gnmi"]
