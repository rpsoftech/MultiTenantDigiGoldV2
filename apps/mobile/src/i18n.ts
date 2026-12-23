/** English strings. Every user-facing string lives here and is shown through `t`. */
const EN: Record<string, string> = {
  'hero.title': 'Save in gold, a little every day',
  'hero.subtitle': 'Buy digital gold at the live rate and redeem at our shop.',
  'footer.note': 'Prices follow the live market rate.',
  'app.loading': 'Loading…',
  'app.notConfigured': 'This app is not set up for a shop.',
  'app.notFound': 'This shop is not available.',
  'app.suspended': 'This shop is not available at the moment.',
  'app.offline': 'We could not load this shop. Check your connection and try again.',
  'app.retry': 'Try again',
};

/** A missing key shows as the key itself, so that gaps are visible. */
export function t(key: string): string {
  return EN[key] ?? key;
}
