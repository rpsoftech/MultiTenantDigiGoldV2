# Page config samples

Paste one into `/admin/page-config` on a shop's domain (signed in as the owner), press **Check**, then **Save and publish**. Saving replaces the whole config and is public at once; restore an older version to undo it.

| File | What it shows |
| --- | --- |
| `minimal.json` | The smallest useful config: a home page with a header. The customer pages (`/vault`, `/buy`, `/sip`, `/withdraw`) come out empty. |
| `full.json` | Home and all customer pages, the same layout a new shop gets. |
| `other-look.json` | All pages with other colours and the other variant of each section. |

Change `brandName` to your shop's name.

## Rules

- `schemaVersion` is `1`. `theme` needs `primaryColor`, `backgroundColor` and `textColor` as `#rrggbb`.
- `pages.home` is required. Each page has a `sections` list.
- A section has `type`, `variant` and `props`:

| `type` | `variant` | `props` |
| --- | --- | --- |
| `header` | `classic`, `centered`, `minimal` | `brandName`, `links`, optional `logoUrl` |
| `hero` | `banner`, `split`, `plain` | `titleKey`, optional `subtitleKey`, `imageUrl`, `cta` |
| `footer` | `columns`, `simple` | `noteKey`, `links` |
| `balance` | `card`, `compact` | `titleKey` |
| `passbook` | `list`, `table` | `titleKey` |
| `buy` | `stacked`, `split` | `titleKey`, `metals` |
| `sip` | `card`, `plain` | `titleKey`, `metals` |
| `withdrawal` | `steps`, `plain` | `titleKey`, `metals`, `payoutTypes` |

- `metals`: `gold`, `silver`. `payoutTypes`: `cash`, `coin`, `ornament_rebate`.
- A link is `{ "labelKey": "...", "href": "..." }`. `href` may be a site path, `#anchor`, `http(s)`, `mailto:` or `tel:`. `logoUrl` and `imageUrl` may be a site path or `http(s)`.
- `...Key` values are translation keys (for example `hero.title`). An unknown key is shown as it is written.
- At most 64 KiB.
