# Angular SSR web app. Build from the repository root:
#   docker build -f deploy/docker/web.Dockerfile .
ARG NODE_VERSION=22
ARG ALPINE_VERSION=3.22

FROM node:${NODE_VERSION}-alpine${ALPINE_VERSION} AS build
ARG WEB_PROJECT=web
WORKDIR /src
COPY package.json package-lock.json nx.json ./
COPY apps/web/package.json apps/web/package.json
COPY packages packages
RUN --mount=type=cache,target=/root/.npm npm ci --workspace=apps/web --include-workspace-root
COPY apps/web apps/web
RUN npx nx build ${WEB_PROJECT} --configuration=production

FROM node:${NODE_VERSION}-alpine${ALPINE_VERSION} AS runtime
ARG VERSION=dev
LABEL org.opencontainers.image.version="${VERSION}"
ENV NODE_ENV=production PORT=4000
WORKDIR /app
COPY --from=build --chown=node:node /src/apps/web/dist/web ./dist
USER node
EXPOSE 4000
CMD ["node", "dist/server/server.mjs"]
