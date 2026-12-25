import { Component, input } from '@angular/core';
import { HeaderSection } from '@digigold/config-schema';
import { TranslatePipe } from '../i18n/translate.pipe';

@Component({
  selector: 'app-header-section',
  imports: [TranslatePipe],
  template: `
    <header class="hdr" [class]="'hdr v-' + section().variant">
      <!-- The logo takes the place of the name, which stays as its text alternative. -->
      <a class="brand" href="/">@if (section().props.logoUrl; as logo) {<img [src]="logo" [alt]="section().props.brandName" />} @else {<ng-container>{{ section().props.brandName }}</ng-container>}</a>
      @if (section().variant !== 'minimal') {
        <nav>
          @for (l of section().props.links; track $index) {
            <a [href]="l.href">{{ l.labelKey | t }}</a>
          }
        </nav>
      }
    </header>
  `,
  styles: `
    .hdr { display: flex; align-items: center; justify-content: space-between; padding: 1rem 1.5rem; background: var(--primary); color: #fff; }
    .hdr.v-centered { flex-direction: column; gap: 0.5rem; }
    .hdr.v-minimal { justify-content: center; }
    a { color: inherit; text-decoration: none; margin-left: 1rem; }
    .brand { font-weight: 700; font-size: 1.25rem; margin-left: 0; }
    .brand img { display: block; max-width: 12rem; max-height: 2.5rem; }
  `,
})
export class HeaderSectionComponent {
  readonly section = input.required<HeaderSection>();
}
