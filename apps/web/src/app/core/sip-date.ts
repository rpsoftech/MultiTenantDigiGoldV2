/**
 * The first debit of a plan that does not exist yet, by the rules of docs/sip.md. The api gives no preview, so the form
 * works the date out to show it before the customer confirms; an existing plan always shows the api's `next_run_at`.
 * Dates only: no price or amount is involved.
 */
import type { SipFrequency } from '../api/types';

/** India is 5 h 30 min ahead of UTC all year. */
const IST_MS = 330 * 60_000;

export interface SipSchedule {
  frequency: SipFrequency;
  /** HH:MM, India time. */
  run_time: string;
  day_of_week?: number;
  day_of_month?: number;
}

/** The first debit time strictly after `after` (epoch milliseconds). Market holidays are not known here. */
export function firstDebit(s: SipSchedule, after: number): Date {
  const [hours, minutes] = s.run_time.split(':').map(Number) as [number, number];
  // A date whose UTC fields read as India's clock.
  const now = new Date(after + IST_MS);
  const at = (month: number, day: number) => new Date(Date.UTC(now.getUTCFullYear(), month, day, hours, minutes));
  const weekend = (d: Date) => d.getUTCDay() === 0 || d.getUTCDay() === 6;
  const later = (d: Date) => d.getTime() > now.getTime();

  if (s.frequency === 'monthly') {
    // The month before is tried too: a weekend day can move across the month end and still lie ahead.
    for (let i = -1; i < 3; i++) {
      let day = at(now.getUTCMonth() + i, s.day_of_month!);
      while (weekend(day)) day = new Date(day.getTime() + 24 * 60 * 60_000);
      if (later(day)) return new Date(day.getTime() - IST_MS);
    }
  }
  for (let i = 0; i < 8; i++) {
    const day = at(now.getUTCMonth(), now.getUTCDate() + i);
    const wanted = s.frequency === 'weekly' ? day.getUTCDay() === s.day_of_week : !weekend(day);
    if (wanted && later(day)) return new Date(day.getTime() - IST_MS);
  }
  throw new RangeError('no first debit for this schedule');
}
