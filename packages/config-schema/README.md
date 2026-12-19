# config-schema

Versioned JSON config for tenant pages: types, validation, schema migration and the `ConfigSource` interface with an in-memory implementation.

- `validateConfig` / `assertValidConfig` check a config against the current schema version.
- `migrateConfig` upgrades older stored configs.
- `ConfigSource` covers published config, draft, publish and rollback. Versions are append-only; rollback publishes a copy of an old version as a new one.
