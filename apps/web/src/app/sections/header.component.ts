import { Component, input } from '@angular/core';
import { HeaderSection } from '@digigold/config-schema';
import { TranslatePipe } from '../i18n/translate.pipe';

@Component({
  selector: 'app-header-section',
  imports: [TranslatePipe],
  template: `
    <header class="hdr" [class]="'hdr v-' + section().variant">
      <a class="brand" href="/">{{ section().props.brandName }}</a>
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
  `,
})
export class HeaderSectionComponent {
  readonly section = input.required<HeaderSection>();
}
