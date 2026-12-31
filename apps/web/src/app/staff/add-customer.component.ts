import { Component, DestroyRef, inject, input, output, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CounterApi } from './counter-api';
import { ADD_ERRORS, DEAD_CODES } from './counter-errors';
import { CustomerMatch } from './counter-types';
import { staffPage } from './staff-page';

/**
 * Staff add the customer in front of them: the name, then the code that went to the phone. There is no account until
 * the code is entered.
 */
@Component({
  selector: 'app-add-customer',
  imports: [TranslatePipe, ErrorBannerComponent],
  template: `
    @if (!open()) {
      <button type="button" class="add" (click)="start()">{{ 'counter.add.start' | t }}</button>
    } @else {
      <h2>{{ 'counter.add.title' | t }}</h2>
      <form class="add-details" (submit)="$event.preventDefault(); send()" novalidate>
        <label for="cc-first">{{ 'counter.add.firstName' | t }}</label>
        <input id="cc-first" maxlength="100" autocomplete="off" [value]="first()" (input)="first.set($any($event.target).value)" />
        <label for="cc-last">{{ 'counter.add.lastName' | t }}</label>
        <input id="cc-last" maxlength="100" autocomplete="off" [value]="last()" (input)="last.set($any($event.target).value)" />
        <button type="submit" [disabled]="page.busy()">{{ 'counter.add.send' | t }}</button>
      </form>
      @if (request()) {
        <form class="add-confirm" (submit)="$event.preventDefault(); confirm()" novalidate>
          <p role="status">{{ 'counter.add.sent' | t }}</p>
          <label for="cc-add-code">{{ 'counter.add.code' | t }}</label>
          <input id="cc-add-code" inputmode="numeric" maxlength="6" autocomplete="off" [value]="code()" (input)="code.set($any($event.target).value)" />
          <button type="submit" [disabled]="page.busy()">{{ 'counter.add.confirm' | t }}</button>
        </form>
      }
      <app-error-banner [messageKey]="page.error()" />
    }
  `,
})
export class AddCustomerComponent {
  /** The number that was searched for and not found. */
  readonly phone = input.required<string>();
  /** The account of the number, whether it was made here or was there already. */
  readonly added = output<CustomerMatch>();
  /** Staff chose to add the customer: that the number was not found needs no saying any more. */
  readonly started = output<void>();
  readonly open = signal(false);
  readonly first = signal('');
  readonly last = signal('');
  readonly code = signal('');
  /** The request a code was sent for. */
  readonly request = signal<string | null>(null);
  readonly page = staffPage('/admin/counter');
  private readonly api = inject(CounterApi);
  private gone = false;

  constructor() {
    // The number on screen may be changed while an answer is on its way: it is for no one then.
    inject(DestroyRef).onDestroy(() => (this.gone = true));
  }

  start(): void {
    this.open.set(true);
    this.started.emit();
  }

  async send(): Promise<void> {
    const first = this.first().trim();
    if (!first) return this.page.error.set('counter.error.firstName');
    await this.page.change(async () => {
      const r = await this.api.addCustomer({ phone: this.phone(), first_name: first, last_name: this.last().trim() });
      if (this.gone) return;
      this.code.set('');
      if (r.status === 'code_sent') this.request.set(r.request_uuid);
      else this.added.emit(r.customer);
    }, ADD_ERRORS);
  }

  async confirm(): Promise<void> {
    const request = this.request();
    const code = this.code().trim();
    if (!request) return;
    if (!/^\d{6}$/.test(code)) return this.page.error.set('counter.error.code');
    await this.page.change(async () => {
      try {
        const r = await this.api.confirmCustomer(request, code);
        if (!this.gone) this.added.emit(r.customer);
      } catch (e) {
        // This code is finished: only a new one helps.
        if (e instanceof ApiError && DEAD_CODES.includes(e.code)) this.request.set(null);
        throw e;
      }
    }, ADD_ERRORS);
  }
}
