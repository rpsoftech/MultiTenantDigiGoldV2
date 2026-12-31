import { Component, inject } from '@angular/core';
import { RouterOutlet } from '@angular/router';
import { ActingBarComponent } from './staff/acting-bar.component';
import { ActingSession } from './staff/acting.service';

@Component({
  imports: [RouterOutlet, ActingBarComponent],
  selector: 'app-root',
  // When the acting session of a page is over, no screen is left on it.
  template: `
    <app-acting-bar />
    @if (acting.phase() !== 'over') {
      <router-outlet />
    }
  `,
})
export class App {
  readonly acting = inject(ActingSession);
}
