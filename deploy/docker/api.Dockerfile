# API service. Extends the generic Go image with the api defaults.
# Build from the repository root: docker build -f deploy/docker/api.Dockerfile .
ARG GO_VERSION=1.26.12
ARG ALPINE_VERSION=3.24

FROM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS build
ARG SERVICE_DIR=apps/api
ARG MAIN_PKG=./cmd/api
ARG VERSION=dev
WORKDIR /src
COPY ${SERVICE_DIR}/go.mod ${SERVICE_DIR}/go.sum* ${SERVICE_DIR}/
WORKDIR /src/${SERVICE_DIR}
RUN --mount=type=cache,target=/go/pkg/mod go mod download
WORKDIR /src
COPY ${SERVICE_DIR} ${SERVICE_DIR}
WORKDIR /src/${SERVICE_DIR}
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/service ${MAIN_PKG}

FROM alpine:${ALPINE_VERSION} AS runtime
RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S app && adduser -S -G app app
ARG VERSION=dev
LABEL org.opencontainers.image.version="${VERSION}"
ENV PORT=8080
COPY --from=build /out/service /usr/local/bin/service
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/service"]
