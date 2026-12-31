# Staff two factor sign in

Staff sign in with an email and password, and then with a six digit code from an authenticator app (TOTP, RFC 6238).

- **Who must use it.** `STAFF_TOTP_ROLES` lists the roles (`owner`, `counter_staff`, `accountant`). Empty means `owner`
  when `SECRETS_KEYS` is set, and nobody without it (the API logs a warning). `none` turns it off on purpose. Naming a
  role without `SECRETS_KEYS` stops the API at start, because those staff could never sign in. Other roles use a code
  once they have set it up.
- **Login.** A correct password for a staff member who needs a second step returns `mfa` (status `required` or
  `enrollment_required`, token valid 5 minutes) and no session. `required` is finished at `/v1/auth/staff/login/totp`
  with a code or a recovery code. `enrollment_required` starts at `/v1/auth/staff/login/totp/setup`, which returns the
  secret once, and ends at `.../confirm` with the first code, which also returns the session and the recovery codes.
- **Storage.** The secret is sealed with the master keys (`SECRETS_KEYS`, see `provider-credentials.md`) and bound to the
  tenant and staff member. Recovery codes are kept as keyed hashes. Both are shown once and never logged or audited. The
  three tables (`staff_totp`, `staff_recovery_codes`, `staff_mfa_challenges`) are not tracked by the change log.
- **Replay.** A time step is accepted once. One step of clock drift either side is allowed.
- **Limits and audit.** Wrong codes are limited to 5 per staff member and 20 per client address in 15 minutes, and a
  second step token allows 5 wrong codes. Audit actions: `staff_login_password_ok`, `staff_totp_failed`,
  `staff_totp_blocked`, `staff_recovery_code_used`, `staff_totp_setup_started`, `staff_totp_enabled`,
  `staff_recovery_codes_renewed`, `staff_login_blocked` (reason `two_factor_unavailable`).
- **Fail closed.** If a second factor is required and there are no master keys, sign in is refused (`503`), never skipped.
- **Lost phone and recovery.** A recovery code signs in once. An owner reset of another member's second factor comes
  with staff management.
