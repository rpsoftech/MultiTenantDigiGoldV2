# Contributor notes

Things learnt while working on this repository that are easy to trip over. The rules are in [AGENTS.md](../AGENTS.md);
this page only adds what they do not say. Add to it when something costs you time, and delete what stops being true.

## Running tests on your own machine

- **A green run can mean the tests were skipped.** Database tests skip without `TEST_DATABASE_URL`. Set
  `REQUIRE_TEST_DB=1` so they fail instead. The other variables CI sets (Redis, a fresh cluster, an S3 server, the
  PostgreSQL client) are in `.github/workflows/api.yml`, each with its `REQUIRE_` switch.
- **Watch the Go build cache.** Many parallel worktrees running the full suite grew it to about 100 GB and filled the
  system drive. Docker then stopped and would not start again. `go clean -cache` frees it when no build is running;
  `GOCACHE`, `GOTMPDIR` and `TEMP` can point at a bigger drive.
- **One browser test stack per machine.** The stack in [e2e](../e2e/README.md) has a fixed compose project name and
  needs port 80, so two worktrees cannot run it at the same time.
- Give your test containers a name prefix for your task, so that you remove your own and nobody else's.

## Tests that fail only sometimes

- Savings plan debits are planned 24 hours ahead, and only Monday to Friday (IST). A browser test that creates a plan
  and reads "today" or "tomorrow" depends on when it runs. See the SIP list test in
  `e2e/tests/stack/owner-shop.spec.mjs` for how it is pinned (run time 23:59, weekend case handled).
- The same commit can pass the push run and fail the pull request run for this reason. Read the failed assertion
  before running it again.

## Guard tests that new work must satisfy

A red run in one of these usually means a list needs a new entry, not that the test is wrong.

| Adding | Test | What it wants |
| --- | --- | --- |
| a route that changes state | `TestEveryWriteRouteIsClassified` (`apps/api/internal/flowtest`) | the route classified; a money route also needs a scenario for repeats and for another shop |
| code that writes to the ledger | `TestEveryLedgerWriterIsClassified` (same file) | the writer classified |
| a table | `archtest`, the export and the change log tests | an owner, and a decision on export and on change logging |
| an endpoint | `npm run check` in `api/` | the OpenAPI file, the collection and the embedded copy in step |
| an event payload | the secret scan at the end of every flow test (`eventstest.Leaks`) | no field named like a secret, and no six digit number (it reads as a one time code) except under `amount_paise` and `quantity_mg` |
| a screen | `checkScreen` in the browser tests | no accessibility failure and no sideways scroll at phone width |

## Several pull requests at once

- **No text conflict does not mean they work together.** One pull request made an invoice require a customer name;
  tests from other pull requests created customers without one. Before merging a batch, merge them all into a scratch
  branch and run every test.
- `git merge-tree --write-tree --name-only <base> <head>` shows which files would conflict without touching a
  checkout.
- Files that several screens pass through conflict most: the web `staff/shop-api.ts`, the routes and links of the
  customer pages, and `apps/mobile/src/app.ts`.
- Migration numbers: hand them out before the work starts. If two clash, the second to merge renumbers.

## Merging and after

- Pull requests target a staging branch, which is not the default branch, so `Closes #N` does not close the issue.
  Close it by hand with a link to the pull request.
- Pull requests are squash merged. `gh pr merge <n> --squash --match-head-commit <sha>` merges only the commit that
  was reviewed. Write the subject and body yourself so that no unwanted trailer comes along.
- A commit after the review means the pull request has not been reviewed.
- After a merge, read the checks of the staging branch too, not only those of the pull request.

## Product behaviour that looks like a bug and is not

- A withdrawal is a weight. It has no market rate and no value, and works while the market is closed. If the shop sets
  it against an order, the shop decides the amount. Do not add a price back to completion, receipts or exports.
- The owner of a lapsed shop can see failed refunds but cannot retry them, because a lapsed shop is read only.
- Only the last refund retry key is remembered. This is written into the API description on purpose.
- Without a SIP provider the web and mobile apps hide savings plans ([sip.md](sip.md)).

## Open points from reviews

Not blockers when they were raised (December 2026). Check the code before acting, and delete a line once it is done.

- The customer profile answers (`apps/api/internal/auth/profile.go`) do not set the no store header that other
  personal data answers set (#203).
- `ledger` accepts a withdrawal posting that carries a value or a rate; it could refuse one (#205).
- The loop that loads more rows in `e2e/tests/stack/platform.spec.mjs` does not wait for the answer and has no upper
  bound (#208).
- Smaller notes are in the review comments of #201, #206 and #209.
- To decide: a platform user acting as a shop can reverse a wrong ledger entry. It is audited. Confirm this is wanted.
