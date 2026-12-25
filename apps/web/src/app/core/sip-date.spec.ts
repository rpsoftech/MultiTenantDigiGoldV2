import { firstDebit, SipSchedule } from './sip-date';

/** The India time of the debit, for a "now" given in India time. */
const next = (s: Partial<SipSchedule>, now: string) =>
  firstDebit({ frequency: 'daily', run_time: '10:00', ...s }, Date.parse(`${now}+05:30`)).toISOString();
const ist = (at: string) => new Date(`${at}+05:30`).toISOString();

describe('first debit of a new plan', () => {
  it('daily: today before the time, else the next weekday', () => {
    expect(next({}, '2026-12-25T09:59:00')).toBe(ist('2026-12-25T10:00:00')); // a Friday
    expect(next({}, '2026-12-25T10:00:00')).toBe(ist('2026-12-28T10:00:00'));
  });

  it('weekly: the chosen weekday', () => {
    expect(next({ frequency: 'weekly', day_of_week: 3 }, '2026-12-25T09:00:00')).toBe(ist('2026-12-30T10:00:00'));
    expect(next({ frequency: 'weekly', day_of_week: 5 }, '2026-12-25T11:00:00')).toBe(ist('2027-01-01T10:00:00'));
  });

  it('monthly: the chosen day, moved off a weekend, into the next month when it has passed', () => {
    expect(next({ frequency: 'monthly', day_of_month: 28 }, '2026-12-25T09:00:00')).toBe(ist('2026-12-28T10:00:00'));
    expect(next({ frequency: 'monthly', day_of_month: 5 }, '2026-12-25T09:00:00')).toBe(ist('2027-01-05T10:00:00'));
    expect(next({ frequency: 'monthly', day_of_month: 2 }, '2026-12-25T09:00:00')).toBe(ist('2027-01-04T10:00:00'));
    // 28 February 2026 is a Saturday: it debits on Monday 2 March, which is still ahead on 1 March.
    expect(next({ frequency: 'monthly', day_of_month: 28 }, '2026-03-01T09:00:00')).toBe(ist('2026-03-02T10:00:00'));
  });

  it('reads the date in India, not in UTC', () => {
    // 23:00 UTC on Thursday is already Friday morning in India.
    expect(firstDebit({ frequency: 'daily', run_time: '10:00' }, Date.parse('2026-12-24T23:00:00Z')).toISOString()).toBe(
      ist('2026-12-25T10:00:00'),
    );
  });
});
