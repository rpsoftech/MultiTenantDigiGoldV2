import { Component, input } from '@angular/core';
import { HeroSection } from '@digigold/config-schema';
import { TranslatePipe } from '../i18n/translate.pipe';

@Component({
  selector: 'app-hero-section',
  imports: [TranslatePipe],
  template: `
    <section class="hero" [class]="'hero v-' + section().variant">
      <div class="copy">
        <h1>{{ section().props.titleKey | t }}</h1>
        @if (section().props.subtitleKey) {
          <p>{{ section().props.subtitleKey | t }}</p>
        }
        @if (section().props.cta; as cta) {
          <a class="cta" [href]="cta.href">{{ cta.labelKey | t }}</a>
        }
      </div>
      @if (section().variant === 'split' && section().props.imageUrl) {
        <img [src]="section().props.imageUrl" alt="" />
      }
    </section>
  `,
  styles: `
    .hero { padding: 3rem 1.5rem; }
    .hero.v-banner { background: var(--primary); color: #fff; text-align: center; padding: 5rem 1.5rem; }
    .hero.v-split { display: flex; gap: 2rem; align-items: center; }
    .hero.v-split img { max-width: 40%; }
    .hero.v-plain { text-align: left; }
    .cta { display: inline-block; margin-top: 1rem; padding: 0.6rem 1.2rem; background: var(--text); color: var(--bg); text-decoration: none; border-radius: 4px; }
  `,
})
export class HeroSectionComponent {
  readonly section = input.required<HeroSection>();
}
