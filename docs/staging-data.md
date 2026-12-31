# Postgres and Redis on the staging server

For **staging only**. Production uses a managed or separate database and redis (in India): do not run this there.

`deploy/compose/compose.data.yml` runs Postgres (the version in `deploy/postgres-version`) and Redis on the same server
as the app, as a compose project of its own, `digigold-data`. A deploy works on the project `digigold`, so
`deploy.sh`, `update.sh`, `rollback.sh` and their `up --remove-orphans` never restart or remove these containers.
Do not set `COMPOSE_PROJECT_NAME` on the server: it replaces both names.

Both ports are published on the gateway of the default docker bridge, `172.17.0.1`. The app containers reach it there.
It is not an address of the public network interface, so nothing is open to the internet.

## First start

Once, before the first `update.sh staging`. From the root of the checkout (here `/opt/digigold`), as the deploy user:

1. Check the gateway address. When it is not `172.17.0.1`, use it everywhere below and set `DATA_BIND_ADDRESS`.

   ```sh
   docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}'
   ```

2. Create the env file of the data stack and set `POSTGRES_PASSWORD` and `REDIS_PASSWORD`, each its own
   `openssl rand -hex 32`. Git ignores `.env.data`, and updates never touch it.

   ```sh
   cp deploy/compose/data.env.example .env.data && chmod 600 .env.data
   ```

3. Start and wait until both are healthy:

   ```sh
   docker compose --env-file .env.data -f deploy/compose/compose.data.yml up -d --wait
   ```

4. Point the app at them, in the app's `.env`:

   ```sh
   DATABASE_URL=postgres://digigold:<POSTGRES_PASSWORD>@172.17.0.1:5432/digigold?sslmode=disable
   REDIS_URL=redis://:<REDIS_PASSWORD>@172.17.0.1:6379/0
   ```

   `sslmode=disable` is for this setup only: the traffic does not leave the server. The first deploy's migrations
   create the application role.

Both containers start again after a reboot (`restart: unless-stopped`).

## Firewall

No port has to be opened, and 5432 and 6379 stay closed in the server's and the provider's firewall.

- Docker writes its own packet filter rules for published ports, so `ufw` and similar rules on incoming traffic neither
  allow nor block them. If the server runs a firewall that drops forwarded traffic in its own tables (firewalld, custom
  nftables rules), allow traffic between the docker bridges; the check below fails otherwise.
- Use Docker Engine 28 or newer.
- A machine on the same local network segment could try to route packets for `172.17.0.1` to the server. To close that
  too, drop them on the public interface (replace `eth0`), and keep the rule across reboots with the server's usual
  firewall tool:

  ```sh
  sudo iptables -t raw -I PREROUTING -i eth0 -d 172.17.0.1 -j DROP
  ```

Check from the server that the app side works, and from another machine that both ports are closed
(`nc -zv <server address> 5432`, the same for 6379):

```sh
docker run --rm redis:7-alpine redis-cli -h 172.17.0.1 ping    # answers NOAUTH: reachable, password needed
```

## Running it

- Status and logs: `docker compose --env-file .env.data -f deploy/compose/compose.data.yml ps` (or `logs`).
- The data is in the volumes `digigold-data_postgres_data` and `digigold-data_redis_data`. `down` keeps them.
  **`down -v` deletes the database.** `docker volume prune -a` would too, while the containers are down.
- An update of the checkout changes the containers only when you run the `up -d --wait` command again. Do that when
  `compose.data.yml` changed; the app is without database and redis for a few seconds.
- Passwords are applied differently: Redis takes a new one on the next `up -d`. Postgres reads its own only when the
  volume is empty, so change it first with `\password digigold` in
  `docker compose ... exec postgres psql -U digigold`, then in `.env.data`. Update the app's `.env` and run
  `update.sh` again.
- A restore test of database backups ([backups.md](backups.md)) needs an empty scratch database of its own:
  `docker compose ... exec postgres createdb -U digigold digigold_scratch`.
- A new Postgres major version is a manual upgrade, see [deployment.md](deployment.md#postgresql-version). Changing the
  image tag alone does not move the data.

## Tests

`deploy/tests/data-compose.sh` checks the compose file (run by `validate.sh`). `deploy/tests/data-live.sh` starts it with
throwaway names and checks access, passwords, that the app's `up --remove-orphans` keeps it and that data survives new
containers. It needs a Linux docker host.
