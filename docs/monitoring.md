# Monitoring and alerts

Issue #134, part of #70. Two small shell scripts run by cron and post to a chat channel. Nothing else to install.

| Where | Script | Checks | Alerts |
|---|---|---|---|
| A second server | `deploy/scripts/monitor-external.sh` | each URL answers 2xx; certificates are not about to end | `uptime`, `certificate` |
| The app server | `deploy/scripts/monitor-host.sh` | disk, memory, containers | `disk`, `memory`, `container`, `docker` |

The second server must not be the app server, and should be at another provider or at least on another machine: a dead
server cannot report itself.

## Severity and routing

| Severity | Meaning | Repeats while it lasts |
|---|---|---|
| `CRITICAL` | Customers or shops are affected now, or will be within days. Act at once. | every hour |
| `WARNING` | Act in working hours. | once a day |

- All alerts go to `ALERT_WEBHOOK_URL`. With `ALERT_WEBHOOK_CRITICAL_URL` set, critical ones go there instead: use a
  channel that notifies the phone of whoever is on call.
- A check must fail `ALERT_AFTER` times in a row (default 2) before the first message, so one lost request is silent.
- A warning that turns critical is sent at once. A check that passes again sends one `RECOVERED` message.
- A message the webhook refused is sent again on the next run.

The webhook is any incoming webhook that takes a JSON body with one text field: Slack, Mattermost and Google Chat
(`ALERT_WEBHOOK_FIELD=text`), Discord (`content`). Its address is a secret: it stays in the env file on the server.

## Set up

Needs `bash`, `curl`, `openssl` and coreutils `timeout`; `flock` (util-linux) stops runs from overlapping.

The scripts are copied out of the checkout on purpose: `update.sh` can switch the app server to an older commit that
does not have them, and monitoring must not stop with it. Copy them again after they change.

On each server, as root, from a checkout of the repository (the second server needs one only for this step, or copy the
files over):

```sh
install -d -m 755 /usr/local/lib/digigold-monitor
install -m 755 deploy/scripts/monitor-*.sh /usr/local/lib/digigold-monitor/
install -d -m 700 /etc/digigold-monitor /var/lib/digigold-monitor
```

App server:

```sh
install -m 600 deploy/monitor/host.env.example /etc/digigold-monitor/host.env
```

Second server:

```sh
install -m 600 deploy/monitor/external.env.example /etc/digigold-monitor/external.env
```

Fill in the env file, then send a test message and run one check by hand (`external` on the second server):

```sh
/usr/local/lib/digigold-monitor/monitor-host.sh /etc/digigold-monitor/host.env --test-alert
/usr/local/lib/digigold-monitor/monitor-host.sh /etc/digigold-monitor/host.env
```

Then add the cron entry, in `/etc/cron.d/digigold-monitor`.

App server:

```cron
*/5 * * * * root /usr/local/lib/digigold-monitor/monitor-host.sh /etc/digigold-monitor/host.env 2>&1 | logger -t digigold-monitor
```

Second server:

```cron
*/2 * * * * root /usr/local/lib/digigold-monitor/monitor-external.sh /etc/digigold-monitor/external.env 2>&1 | logger -t digigold-monitor
```

`journalctl -t digigold-monitor` shows what each run found. The scripts exit with 1 when a check or the webhook failed
and 2 on bad settings.

The second server has a disk too: run `monitor-host.sh` there with an env file of its own that sets `CONTAINERS=` (empty).

What to check from outside: the platform page and one or two tenant domains (a tenant page also proves that the web
server reaches the api and the database). An api address can be added once the reverse proxy serves it: it must answer
2xx without signing in.

After setting up, prove the path once: stop one service (`docker stop digigold-rates-1`), wait for the message, start it
again (`docker start digigold-rates-1`) and wait for `RECOVERED`.

## Known limits

- Nothing alerts when a monitor itself stops (cron off, second server down). Heartbeats are a later part of #70. Until
  then, send a test message once a week.
- Backups and the worker's jobs are not watched here. Look for `ALERT` lines in the worker log
  ([backups.md](backups.md#operations)).

## Runbooks

Commands below run on the app server in the checkout (`/opt/digigold`). `compose` stands for:

```sh
IMAGE_TAG=$(cat deploy/.release/current) docker compose --project-directory deploy/compose --env-file .env -f deploy/compose/compose.server.yml
```

With `BACKUP_STORE=local` or `CHANGELOG_ARCHIVE=local` do not run `compose up` by hand with only this file; the folders
would not be mounted ([backups.md](backups.md#the-backup-folder)). `docker restart <container>` is safe.

## Alert: uptime

An address does not answer, or answers with an error. Critical.

1. Open it yourself. Then `curl -sSI <url>` from the second server: the status or the TLS error narrows it down.
2. No connection at all: is the app server up (provider console)? Is the DNS name still pointing at it (`dig <host>`)?
   Is the reverse proxy running (`systemctl status caddy`, `journalctl -u caddy -n 100`)? Is a firewall closing 80/443?
3. `502` or `503`: a service behind the proxy is down. Run `compose ps` and `compose logs --tail 100 web api`. A web
   server that cannot reach the api answers `503` for tenant domains.
4. `400` on a tenant domain: the api does not know the domain, or the tenant was removed.
5. Began right after a deploy: `deploy/scripts/rollback.sh <staging|production>`
   ([deployment.md](deployment.md#rollback)).
6. Database or redis down: `curl http://127.0.0.1:8080/readyz` on the app server says which. Check the provider.

## Alert: certificate

A certificate ends soon or has ended, or none is presented. The proxy renews about 30 days ahead, so a warning at 21 days
already means renewal is failing.

1. `journalctl -u caddy | grep -iE 'certificate|acme' | tail -50` gives the reason.
2. DNS of that host must still point at the server, and ports 80 and 443 must be open to the internet.
3. Tenant custom domain: the proxy asks the api before issuing. `TLS_ASK_TOKEN` must be the same in the proxy's
   environment and in `.env`, the api must be running, and the tenant must be active. A domain of a tenant that left can
   be removed from `CERT_HOSTS` and `CHECK_URLS`.
4. Rate limit of the certificate authority: wait, do not retry in a loop.
5. After a fix `systemctl reload caddy`. The alert clears on the next run.

## Alert: disk

A filesystem is filling up (warning 80%, critical 90%). A full disk stops the database, redis and the logs.

1. `df -h` and `df -i`, then `du -xh --max-depth=1 <path> | sort -h | tail` to find what grew.
2. Docker images and build leftovers: `docker system df`, then `docker image prune -a --filter until=168h`. This removes
   images no container uses, including the previous release, which a rollback then has to pull again.
3. **Never** run `docker system prune --volumes` or delete volumes: the staging database and redis live in volumes.
4. Backup folder or change log archive: do not delete files by hand. Retention removes old backups; the archive is
   needed for audit. Move to a bigger disk.
5. System logs: `journalctl --vacuum-size=500M`.

## Alert: memory

Memory is nearly used up (warning 85%, critical 95%). Next the kernel kills a process.

1. `free -h` and `docker stats --no-stream` show who uses it.
2. `journalctl -k | grep -i 'out of memory'` shows what was already killed.
3. One service growing without end: `docker restart <container>`, keep its logs, and open an issue.
4. Steadily high everywhere: the server is too small.

## Alert: container

A service has no container, is not running, is restarting or is unhealthy. Critical.

1. `compose ps` and `compose logs --tail 200 <service>`. A missing setting or a database that cannot be reached is
   usually in the last lines.
2. During a deploy this can show for a moment; `deploy/.release/history.log` says what happened.
3. `docker restart <container>` once. If it fails again, roll back
   ([deployment.md](deployment.md#rollback)).
4. `worker` down: no money is lost, events wait in the database, but one time codes and SIP runs stop. Do not leave it.
5. `digigold-data` services (staging database and redis): see the staging data guide, and never recreate their volumes.

## Alert: docker

The docker daemon does not answer, so containers were not checked. Critical.

1. `systemctl status docker` and `journalctl -u docker -n 100`.
2. A full disk or no memory are the usual causes: see [disk](#alert-disk) and [memory](#alert-memory).
3. `systemctl restart docker` restarts every container on the server; they come back by their restart policy.
