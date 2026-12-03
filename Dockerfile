FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
# Cross-compile natively instead of emulating the target architecture.
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /yasno-exporter .

FROM gcr.io/distroless/static-debian13:nonroot
LABEL org.opencontainers.image.authors="Rostyslav Fridman <rostyslav.fridman@gmail.com>"
LABEL org.opencontainers.image.description="An implementation of a Prometheus exporter for Yasno"
LABEL org.opencontainers.image.source=https://github.com/frostyslav/yasno-exporter
LABEL org.opencontainers.image.licenses=GPL-3.0
COPY --from=build /yasno-exporter /yasno-exporter
EXPOSE 9090
ENTRYPOINT ["/yasno-exporter"]
