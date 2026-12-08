# Security scans and dependency updates

Workflow: `.github/workflows/security.yml`. It runs on pull requests that touch Go, npm or scan files, on every push to `main` and `staging/**`, and every Monday (new advisories appear without any code change).

| Job | What it does | Fails when |
| --- | --- | --- |
| govulncheck | One run per Go module (`apps/api`, `services/rates`, `services/vendor`), on the newest patch of the Go series | The code calls a vulnerable function. A vulnerable module that is only required, not called, is reported but passes. |
| npm audit | Root workspace and `api/` | A high or critical advisory exists. Lower severities are listed in the log and arrive as grouped update pull requests. |
| secret scan | gitleaks on the pull request's commits (all history on push and on the weekly run) | A secret-shaped string is found. Config: `.gitleaks.toml`. |

None of these jobs is a required status check. They depend on advisory data that changes daily, so a new advisory must not turn unrelated pull requests red. Treat a red run as a task to fix: update the dependency, or record a reasoned exception.

## Exceptions

- `.gitleaks.toml` allows named dummy values (test secrets, example files). Each entry is one exact value, so a real secret in the same file is still found.
- `.gitleaksignore` lists single findings by fingerprint (`commit:file:rule:line`). Add one only for a proven false positive and say why in a comment.
- A Go vulnerability with no fixed version is not hidden: the job stays red until a fix lands or the code stops calling the function.

## Dependency updates

`.github/dependabot.yml` opens one grouped pull request per ecosystem each Monday morning IST, against `staging/phase-1`: Go modules, npm (root and `api/`), Docker, Compose and GitHub Actions. Minor and patch updates are grouped; majors come as separate pull requests. Postgres and Redis major versions are ignored: the Postgres major is set by hand in `deploy/postgres-version`.

## Repository settings (set by a maintainer)

Push protection and secret scanning alerts are repository settings, not files: Settings, Code security, enable "Secret scanning" and "Push protection". Dependabot alerts and security updates are enabled in the same place.
