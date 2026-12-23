# deploy

Container and deployment files. Full guide: [docs/deployment.md](../docs/deployment.md).

| Path | What |
| --- | --- |
| `docker/` | One Dockerfile per service: `api`, `rates`, `vendor`, `web`. The `api` image also holds the `worker` binary |
| `compose/` | `compose.server.yml` (staging and production, one file), `compose.data.yml` with `data.env.example` (Postgres and Redis on the staging server, [docs/staging-data.md](../docs/staging-data.md)), `compose.yml` plus `compose.local.yml` (local) |
| `caddy/` | `Caddyfile.local` (local development), `Caddyfile.server.example` (sample for the server's own proxy) |
| `scripts/` | `update.sh` (fetch and deploy), `deploy.sh`, `rollback.sh`, run on the server |
| `tests/` | `validate.sh`, static checks also run in CI |

Local run:

```sh
cp .env.example .env   # fill POSTGRES_PASSWORD, DATABASE_URL, REDIS_URL
docker compose --env-file .env -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml up --build
```

Check deploy files: `deploy/tests/validate.sh`.
