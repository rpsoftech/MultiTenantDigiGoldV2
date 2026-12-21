import { TestBed } from '@angular/core/testing';
import { NOW } from '../../core/clock';
import { CountdownComponent } from './countdown.component';
import { expectAllTranslated, markedTranslation } from '../../../testing/dom';

describe('CountdownComponent', () => {
  let t = 0;
  beforeEach(() => {
    t = 1000;
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  function make(durationMs: number, seen = new Set<string>()) {
    TestBed.configureTestingModule({ providers: [{ provide: NOW, useValue: () => t }, markedTranslation(seen)] });
    const f = TestBed.createComponent(CountdownComponent);
    f.componentRef.setInput('durationMs', durationMs);
    const expired = vi.fn();
    f.componentInstance.expired.subscribe(expired);
    f.detectChanges();
    const advance = (ms: number) => {
      t += ms;
      vi.advanceTimersByTime(ms);
      f.detectChanges();
    };
    return { f, el: f.nativeElement as HTMLElement, advance, expired, seen };
  }

  it('shows minutes and seconds and counts down', () => {
    const { el, advance } = make(150_000);
    expect(el.querySelector('strong')?.textContent).toBe('2:30');
    advance(61_000);
    expect(el.querySelector('strong')?.textContent).toBe('1:29');
  });

  it('is a timer and does not read out every second', () => {
    const { el } = make(150_000);
    const timer = el.querySelector('[role=timer]')!;
    expect(timer.getAttribute('aria-live')).toBe('off');
    expect(el.querySelector('[role=status]')?.getAttribute('aria-live')).toBe('polite');
  });

  it('announces at thirty seconds, ten seconds and zero', () => {
    const { el, advance } = make(60_000);
    const say = () => el.querySelector('[role=status]')?.textContent;
    expect(say()).toBe('⟦⟧'.replace('⟦⟧', ''));
    advance(31_000);
    expect(say()).toBe('⟦countdown.thirtyLeft⟧');
    advance(20_000);
    expect(say()).toBe('⟦countdown.tenLeft⟧');
    advance(9_000);
    expect(say()).toBe('⟦countdown.expired⟧');
  });

  it('emits expired once, at zero, and stops at 0:00', () => {
    const { el, advance, expired } = make(3_000);
    advance(2_000);
    expect(expired).not.toHaveBeenCalled();
    advance(1_000);
    expect(expired).toHaveBeenCalledTimes(1);
    advance(10_000);
    expect(expired).toHaveBeenCalledTimes(1);
    expect(el.querySelector('strong')?.textContent).toBe('0:00');
  });

  it('renders only translated words', () => {
    const { el, seen } = make(25_000);
    expectAllTranslated(el, seen);
  });
});
