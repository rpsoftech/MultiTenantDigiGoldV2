# Contributor rules

These rules apply to everyone who changes this repository, people and coding assistants alike.

## Workflow

1. Every task starts as an issue with a checklist.
2. Create a branch for that issue with a real, descriptive name, for example `feat/sip-scheduler` or `fix/ledger-balance-rounding`. Use the prefixes `feat`, `fix`, `chore`, `docs`, `refactor`, `test` and `ci`.
3. Implement the work on that branch and open a pull request that closes the issue.
4. Pull request titles are semantic: `type(scope): short summary`, for example `feat(ledger): add append-only ledger entries`.
5. Tick the issue checklist items in the pull request description as they are completed.
6. Do not push to `main` directly. `main` is protected.

## Backend (Go)

- Use Fiber v3.
- The data layer is context-aware: pass `context.Context` as the first argument through every function that touches the database, cache or network, and honour cancellation and deadlines.
- Metal is stored in milligrams and money in paise, both as integers. Never use floating point for either.
- Balances are derived from the append-only ledger. Never update or delete ledger rows; corrections are new reversing entries.
- The server is the source of truth for prices. Recalculate on every rate lock and purchase. Client-side prices are display only.
- Every write that moves money or metal carries an idempotency key.
- Expose public UUIDs only. Internal numeric ids never leave the server.
- Every tenant-owned table has `tenant_id` and row-level security. Set `app.tenant_id` at the start of each request.

## Security and privacy

- Never commit secrets. Use environment variables and `.env.example`.
- Store only masked KYC data. Never store full Aadhaar or PAN numbers.
- This repository is for code. Business plans, vendor agreements and similar documents are kept elsewhere.

## Code style

- No tool, assistant or product names in code, comments, commit messages, branch names or pull requests.
- Commit messages follow the same semantic format as pull request titles.

## Parallel work on issues

- Run at most 3 work items at the same time. Each issue gets its own branch and its own worktree.
- Branch names are real and descriptive, never random numbers or tool names.
- Before starting, look at all open issues. If several are small and closely related, solve them in one pull request and close all of them from it.
- Open pull requests must not touch the same files. If two issues overlap, sequence them or merge them into one pull request.
- New work always comes with tests. Never delete or weaken an existing test. Share the test plan with the maintainer for review.
- When new issues are raised, tell the maintainer and agree the plan before starting.
- Keep this file current. When the process changes, update it in the same pull request.
