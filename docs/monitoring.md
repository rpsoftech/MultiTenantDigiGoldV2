# Monitoring and alerts

Issues #70 and #134. Two small shell scripts run by cron and post to a chat channel. Nothing else to install.

| Where | Script | Checks | Alerts |
|---|---|---|---|
| A second server | `deploy/scripts/monitor-external.sh` | each URL answers 2xx; certificates are not about to end | `uptime`, `certificate` |
| The app server | `deploy/scripts/monitor-host.sh` | disk space and inodes, memory, containers, age of the vendor rate | `disk`, `memory`, `container`, `docker`, `rates` |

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

What raises each alert. The rules above apply to the scripts; the severity of a silent dead man check is set in the
service that holds it.

| Alert | Raised by | `WARNING` | `CRITICAL` |
|---|---|---|---|
| [uptime](#alert-uptime) | external script | never | no 2xx answer |
| [certificate](#alert-certificate) | external script | ends within 21 days | ends within 7 days, expired or none presented |
| [disk](#alert-disk) | host script | space or inodes 80% used | 90% used, or space cannot be read |
| [memory](#alert-memory) | host script | 85% used, or cannot be read | 95% used |
| [container](#alert-container) | host script | never | missing, not running, unhealthy or restarted |
| [docker](#alert-docker) | host script | never | the daemon does not answer |
| [rates](#alert-rates) | host script | never | market open and no fresh vendor rate |
| [heartbeat](#alert-heartbeat) | dead man service | export silent | worker or backup silent |
| [monitor](#alert-monitor) | dead man service | app server monitor silent | second server monitor silent |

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

- A stopped monitor (cron off, second server down) is only noticed with `MONITOR_HEARTBEAT_URL` set.
- The heartbeat of a monitor does not prove that the chat webhook works while there is nothing to send. Send a test
  message once a week.
- A single restart between two runs raises no alert: a check must fail `ALERT_AFTER` times in a row.
- A heartbeat shows that a job passes, not what each run did. Look for `ALERT` lines in the worker log
  ([backups.md](backups.md#operations)).

## Heartbeats

### Of the monitor scripts

Set `MONITOR_HEARTBEAT_URL` in `host.env` and in `external.env`, each to its own check of a dead man service (see
below). The script calls it at the end of every run, also when a check failed, but not when the chat webhook refused a
message. Set the check to expect a call as often as the cron entry runs and to alert after 15 minutes (app server, every
5 minutes) or 10 minutes (second server, every 2 minutes). The service must be on neither server. A run with broken
settings sends nothing, so it is reported too.

### Of the worker and backups

A server check cannot see a job that stopped doing its work, and nothing on a dead server can say so. The worker
therefore calls an address while it works, and a service outside the app server alerts when the calls stop. Any dead
man check that accepts a plain `GET` will do, for example a push monitor or a cron check. It must not run on the app
server, and it should post to the same channel as the other alerts.

| Setting in `.env` | Called | Set the check to expect |
|---|---|---|
| `HEARTBEAT_WORKER_URL` | every minute while the database and redis answer and every job runs | every 1 minute, alert after 5 |
| `HEARTBEAT_BACKUP_URL` | after each backup pass without an error (every 10 minutes), restore test included | every 10 minutes, alert after 30 |
| `HEARTBEAT_EXPORT_URL` | after each export pass without a failure (every 15 minutes) | every 15 minutes, alert after 60 |

- An empty setting is off. Each job needs its own address. Treat the addresses as secrets; they are never logged.
- A call that fails is logged as `heartbeat not sent` and changes nothing else: the job carries on.
- The backup and export heartbeats need those jobs to be on ([backups.md](backups.md)). The worker logs a warning when
  an address is set for a job that is off.
- Each environment needs its own addresses. With several workers one healthy worker keeps a heartbeat going, so the
  container check still matters.
- The calls carry no data about shops or customers.

After setting the addresses run `deploy/scripts/deploy.sh` or restart the worker with `compose up -d worker`, see each
check turn green, then prove the worker one: `docker stop digigold-worker-1`, wait for the message, `docker start
digigold-worker-1`.

## Traces and metrics

Optional, and off by default. The api and the worker send OpenTelemetry traces and metrics when
`OTEL_EXPORTER_OTLP_ENDPOINT` is set in `.env`, and nothing at all when it is empty: no connection and no extra work.

| Setting | Meaning |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Base address of a collector that takes OTLP over HTTP, for example `http://collector:4318`. gRPC is not supported. A user or password in the address is refused at start: use the headers below. |
| `OTEL_EXPORTER_OTLP_HEADERS` | Headers the collector asks for. A secret. |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | Share of requests to trace. Empty traces all. |

The collector is not part of this repository: run one (the OpenTelemetry Collector, then Prometheus, Grafana or what
you prefer) or use a hosted one, in India. A collector that is down costs only the data it misses; requests and jobs
are not slowed. The log shows `telemetry export failed`. The services are named `digigold-api` and `digigold-worker`.

### What is recorded

- One trace per request (not for `/healthz` and `/readyz`): method, route template such as `/v1/purchases/:uuid`,
  status, request id and the tenant's public uuid (`tenant.id`).
- One trace per event the worker handles: the event type and the attempt.
- Database and redis spans inside those: the query or command name and, on a failure, the database's error code.
  Background polling outside a request or event is not traced, so neither are the scheduled jobs.

Never recorded: paths, query strings, headers, bodies, addresses of callers, SQL text and values, redis keys and
values, event payloads and error messages. Look those up in the log with the request id. A caller's trace headers are
ignored.

### Metrics and alert examples

Sent every 60 seconds. The names below are as a Prometheus setup usually shows them, with the service name in the `job` label; yours may
differ.

| Metric | Prometheus name | Meaning |
|---|---|---|
| `digigold.errors.critical` | `digigold_errors_critical_total` | Log lines that start with `ALERT`, and request panics |
| `digigold.payment.refunds` | `digigold_payment_refunds_total` | Purchase and SIP refunds. `outcome` is `refunded` or `failed`; a SIP refund counts as failed at every try that fails |
| `digigold.outbox.backlog` | `digigold_outbox_backlog` | Events due now and not yet handled; one waiting for its retry time is not counted (from the worker) |
| `digigold.outbox.oldest_age` | `digigold_outbox_oldest_age_seconds` | How long the longest waiting of them has been due |

```yaml
groups:
  - name: digigold
    rules:
      - alert: CriticalError
        expr: sum by (job) (increase(digigold_errors_critical_total[10m])) > 0
        labels: {severity: critical}
        annotations: {summary: "Search the {{ $labels.job }} log for ALERT and panic lines"}
      - alert: RefundFailed
        expr: sum(increase(digigold_payment_refunds_total{outcome="failed"}[15m])) > 0
        labels: {severity: critical}
        annotations: {summary: "A refund failed: the money is still with the gateway, staff must return it"}
      - alert: RefundSpike
        expr: sum(increase(digigold_payment_refunds_total{outcome="refunded"}[1h])) > 10
        labels: {severity: warning}
        annotations: {summary: "Many refunds: check prices, the rate feed and the payment gateway"}
      - alert: OutboxStuck
        expr: max(digigold_outbox_oldest_age_seconds) > 600
        for: 5m
        labels: {severity: critical}
        annotations: {summary: "Events are not being handled: one time codes and messages are waiting"}
      - alert: OutboxBacklog
        expr: max(digigold_outbox_backlog) > 500
        for: 10m
        labels: {severity: warning}
        annotations: {summary: "The worker is falling behind"}
      - alert: OutboxNotReported
        expr: absent(digigold_outbox_backlog)
        for: 10m
        labels: {severity: warning}
        annotations: {summary: "No worker is sending metrics"}
```

The thresholds are a starting point; set them after watching real traffic. These alerts add to the ones above and do
not replace them: they depend on a collector, which may be down when the platform is.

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
6. Database or redis down: `curl http://127.0.0.1:8080/readyz` on the app server says which (use `API_PORT` of
   `.env` when it is set). Check the provider.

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
6. Inodes used up (`df -i`) with space left: something writes many small files.
   `du --inodes -x --max-depth=2 / | sort -n | tail` finds it.

## Alert: memory

Memory is nearly used up (warning 85%, critical 95%). Next the kernel kills a process.

1. `free -h` and `docker stats --no-stream` show who uses it.
2. `journalctl -k | grep -i 'out of memory'` shows what was already killed.
3. One service growing without end: `docker restart <container>`, keep its logs, and open an issue.
4. Steadily high everywhere: the server is too small.

## Alert: container

A service has no container, is not running, is restarting, is unhealthy or was restarted by docker since the last check.
Critical. After restarts the container may look healthy: `docker inspect --format '{{.RestartCount}}' <container>` and
`compose logs` show the crashes.

1. `compose ps` and `compose logs --tail 200 <service>`. A missing setting or a database that cannot be reached is
   usually in the last lines.
2. During a deploy this can show for a moment; `deploy/.release/history.log` says what happened.
3. `docker restart <container>` once. If it fails again, roll back
   ([deployment.md](deployment.md#rollback)).
4. `worker` down: no money is lost, events wait in the database, but one time codes and SIP runs stop. Do not leave it.
5. `digigold-data` services (staging database and redis): see the staging data guide, and never recreate their volumes.

## Alert: heartbeat

A check stopped being called. Critical for the worker (one time codes and SIP runs stop with it) and for backups.

1. `compose ps worker` and `compose logs --since 1h worker`. A stopped or unhealthy worker: see
   [container](#alert-container).
2. Worker heartbeat: `docker exec digigold-worker-1 wget -qO- http://127.0.0.1:8083/readyz` names what is down
   (`database`, `redis`, `jobs`). `jobs` stopped: find `ALERT worker job panicked` or `worker job stopped` in the log,
   keep the log, `docker restart digigold-worker-1` and open an issue.
3. Backup or export heartbeat with a healthy worker: find the `ALERT` lines in the log
   ([backups.md](backups.md#operations)). The job retries by itself; the heartbeat returns with the first clean pass.
4. The log says `heartbeat not sent`: the job works but the call does not arrive. Check the address in `.env`, outbound
   access from the server and the check service itself.
5. No log line at all and everything runs: the address in the container is empty or old. Restart the worker after a
   change to `.env`.

## Alert: monitor

A monitor script stopped calling its dead man check. While it lasts, nothing watches that part.

1. Log in to the server of that monitor. A server that cannot be reached is the reason: check the provider console.
2. `journalctl -t digigold-monitor --since -1h`. Nothing there: cron is off or `/etc/cron.d/digigold-monitor` is gone.
3. `monitor: set ...` or `... is not installed`: fix the env file or install the tool, then run the script by hand.
4. `the chat webhook did not accept the message`: the webhook was removed or changed. Put the new one in the env file
   and send `--test-alert`. Alerts that are waiting go out on the next run.
5. `monitor: heartbeat not sent`: check the address in the env file, outbound access and the check service.

## Alert: rates

No fresh vendor rate has arrived while the market is open, so dynamic prices are refused: no buying, no SIP debits at a
dynamic price. Critical. Fixed price shops are not affected.

The rate service decides this with the same limit as its `rates:stale` event (`RATE_MAX_AGE_SECONDS`), and also logs
`ALERT no fresh rate while the market is open` once per outage. The host script asks it on every run
(`GET /ratesz` inside the rates container), so the message needs `ALERT_AFTER` runs: about 10 minutes with the cron entry
above.

1. `compose logs --since 30m vendor`. `rate feed disconnected` names why the feed cannot connect; it keeps trying by
   itself. `rate stored but not forwarded` means the rate service did not take it. `VENDOR_RATE_FEED is not set` means
   there is no feed and someone has to type rates.
   `ALERT rate from the feed refused` means the feed's price is too far from the last published one (the line has both
   rates and the limit). Check the market price elsewhere. If the move is real, type the current rate in the operator
   panel and confirm it; if not, the feed is wrong and must not be confirmed
   ([jump limit](../services/vendor/README.md#the-jump-limit)).
2. Type the current rate of each metal in the vendor operator panel
   ([vendor service](../services/vendor/README.md)). It is good for `RATE_MAX_AGE_SECONDS` only, so this proves the
   path rather than replacing the feed.
3. A holiday the rate service does not know about: add it (`MARKET_HOLIDAYS`, or the redis set `rates:holidays`).
4. A server where no feed runs and no shop sells at a dynamic price: set `RATES_CHECK=off` in `host.env`.

The check follows the rate service only. A rate service that is down or older than this check is reported by the
[container](#alert-container) alert, not here.

## Alert: docker

The docker daemon does not answer, so containers were not checked. Critical.

1. `systemctl status docker` and `journalctl -u docker -n 100`.
2. A full disk or no memory are the usual causes: see [disk](#alert-disk) and [memory](#alert-memory).
3. `systemctl restart docker` restarts every container on the server; they come back by their restart policy.
