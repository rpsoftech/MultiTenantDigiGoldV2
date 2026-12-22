# API image. It holds two binaries: the HTTP API (default entrypoint) and the worker (event consumer and jobs).
# The worker runs from the same image: entrypoint /usr/local/bin/worker, see deploy/compose/compose.yml.
# Build from the repository root: docker build -f deploy/docker/api.Dockerfile .
ARG GO_VERSION=1.26.12
ARG ALPINE_VERSION=3.24

FROM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS build
ARG SERVICE_DIR=apps/api
ARG MAIN_PKG=./cmd/api
ARG WORKER_PKG=./cmd/worker
ARG VERSION=dev
WORKDIR /src
COPY ${SERVICE_DIR}/go.mod ${SERVICE_DIR}/go.sum* ${SERVICE_DIR}/
WORKDIR /src/${SERVICE_DIR}
RUN --mount=type=cache,target=/go/pkg/mod go mod download
WORKDIR /src
COPY ${SERVICE_DIR} ${SERVICE_DIR}
WORKDIR /src/${SERVICE_DIR}
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/service ${MAIN_PKG} \
    && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/worker ${WORKER_PKG}

FROM alpine:${ALPINE_VERSION} AS runtime
# The uid and gid of "app" are fixed: the host backup folder is owned by them (docs/deployment.md). Do not change them.
# postgresql18-client (pg_dump, pg_restore) is for the worker's backup job; its major version is deploy/postgres-version.
RUN apk add --no-cache ca-certificates tzdata wget postgresql18-client \
    && addgroup -S -g 10001 app && adduser -S -u 10001 -G app app
ARG VERSION=dev
LABEL org.opencontainers.image.version="${VERSION}"
ENV PORT=8080
COPY --from=build /out/service /usr/local/bin/service
COPY --from=build /out/worker /usr/local/bin/worker
# Migrations ship in the image so the deploy can run "service migrate" from the exact release it deploys.
COPY db/migrations /app/db/migrations
ENV MIGRATIONS_DIR=/app/db/migrations
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/service"]
