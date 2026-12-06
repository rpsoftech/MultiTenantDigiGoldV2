import { Component, input } from '@angular/core';
import { FooterSection } from '@digigold/config-schema';
import { TranslatePipe } from '../i18n/translate.pipe';

@Component({
  selector: 'app-footer-section',
  imports: [TranslatePipe],
  template: `
    <footer class="ftr" [class]="'ftr v-' + section().variant">
      <p>{{ section().props.noteKey | t }}</p>
      <nav>
        @for (l of section().props.links; track l.href) {
          <a [href]="l.href">{{ l.labelKey | t }}</a>
        }
      </nav>
    </footer>
  `,
  styles: `
    .ftr { padding: 1.5rem; border-top: 1px solid #ddd; }
    .ftr.v-columns { display: flex; justify-content: space-between; }
    .ftr.v-simple { text-align: center; }
    a { margin-right: 1rem; color: inherit; }
  `,
})
export class FooterSectionComponent {
  readonly section = input.required<FooterSection>();
}
