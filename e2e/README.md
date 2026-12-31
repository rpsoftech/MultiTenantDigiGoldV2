# Browser end-to-end and accessibility tests

Chromium drives the web app served by the compose stack, at desktop and phone width, in the light and the dark system
theme. CI runs them in `.github/workflows/e2e.yml`.

## Run

Needs Docker, Node 22 or newer and port 80 free. From the repository root:

```sh
npm ci
cd e2e
npm ci
npx playwright install chromium
npm run build:demo
npm run up       # builds and starts the stack as compose project "digigold-e2e"
npm test
npm run down     # removes it and its data
```

`npm run up` writes throwaway secrets to `e2e/.state/env` and creates the shop `shop.localhost` with a fixed price, so
no vendor rate or open market is needed. `npm run down` before the next `up` starts from an empty database; delete
`.state` as well to get new secrets.

The tests stop and start the api and clear the sign in rate limits. Never point them at a real server.

## What runs where

| Folder | Against |
| --- | --- |
| `tests/stack` | the production images behind the proxy, real api and database |
| `tests/demo` | a `demo` build of the web app: balance, passbook, SIP and draft preview screens with demo data |
| `tests/a11y.spec.mjs` | the accessibility check itself, on small pages of its own |
| `tests/outage.spec.mjs` | the stack with the api stopped, run last |

Two things are stood in for. The market closed answer is put in by a test (`page.route`), because a fixed price never
closes. The payment gateway is `e2e/gateway`: a container that answers as `api.razorpay.com` inside the stack, with a
certificate only the test api and worker trust, and a stand-in for the checkout script in the browser. No server
compose file includes it, and the api has no setting that points it elsewhere.

`npm run build:demo` also checks that a build holding demo data is refused unless `ALLOW_MOCK_BUILD=true`.

## Accessibility

`checkScreen` in `lib/a11y.mjs` runs axe (WCAG 2.2 A and AA) on each screen and state, and fails when the page scrolls
sideways. Failures the app already has are listed there as `KNOWN`. A new failure fails the run, and so does a listed
one that stops happening: remove the entry in the change that fixes it. Never add an entry to get a change through.

The app has no dialogs yet, and no dark theme of its own: the dark runs show what a visitor with a dark system sees.
A new screen or dialog needs a test that calls `checkScreen`.
