# config-schema

Versioned JSON config for tenant pages: types, validation, schema migration and the `ConfigSource` interface with an in-memory implementation.

- `validateConfig` / `assertValidConfig` check a config against the current schema version.
- `migrateConfig` upgrades older stored configs.
- A hidden section is moved out of a page's `sections` into its `hidden` list, with its place (`at`). Renderers read
  `sections` only, so they need no change to leave it out. It is still part of the public document: hiding is for layout,
  not for secrets.
- `ConfigSource` covers published config, draft, publish and rollback. Versions are append-only; rollback publishes a copy of an old version as a new one.
