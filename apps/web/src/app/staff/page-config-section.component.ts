import { Component, computed, inject, input, output } from '@angular/core';
import { LinkConfig, METALS, PAYOUT_TYPES, SectionConfig, VARIANTS } from '@digigold/config-schema';
import { TranslatePipe, TranslationService } from '../i18n/translate.pipe';
import { problemsAt } from './page-config-draft';
import { Field, fieldsOf } from './page-config-fields';
import { PageConfigMediaApi } from './page-config-media-api';
import { PageConfigUploadComponent } from './page-config-upload.component';

/** The form of one section: its design style and every property the schema gives it. */
@Component({
  selector: 'app-page-config-section',
  imports: [TranslatePipe, PageConfigUploadComponent],
  template: `
    <label [for]="prefix() + '-variant'">{{ 'pageconfig.field.variant' | t }}</label>
    <select [id]="prefix() + '-variant'" class="variant" (change)="setVariant($any($event.target).value)">
      @for (v of variants(); track v) {
        <option [value]="v" [selected]="v === section().variant">{{ 'pageconfig.variant.' + v | t }}</option>
      }
    </select>

    @for (f of fields(); track f.name) {
      @switch (f.kind) {
        @case ('link') {
          <fieldset [attr.data-field]="f.name">
            <legend>{{ 'pageconfig.field.' + f.name | t }}</legend>
            @if (link(f.name); as l) {
              <label [for]="prefix() + '-cta-label'">{{ 'pageconfig.field.labelKey' | t }}</label>
              <input [id]="prefix() + '-cta-label'" class="label-key" [value]="l.labelKey"
                (input)="setLink(f.name, 'labelKey', $any($event.target).value)" />
              @if (shownAs(l.labelKey); as shown) {
                <p class="hint">{{ 'pageconfig.shownAs' | t }} <span data-value>{{ shown }}</span></p>
              }
              <label [for]="prefix() + '-cta-href'">{{ 'pageconfig.field.href' | t }}</label>
              <input [id]="prefix() + '-cta-href'" class="href" [value]="l.href" [attr.aria-invalid]="invalid(f.name + '.href', f.name)"
                [attr.aria-describedby]="prefix() + '-cta-err'" (input)="setLink(f.name, 'href', $any($event.target).value)" />
              <div [id]="prefix() + '-cta-err'">
                @for (p of problems(f.name + '.href', f.name); track p) {
                  <p class="err">{{ 'pageconfig.fieldProblem' | t }} <span data-value>{{ p }}</span></p>
                }
              </div>
              <button type="button" class="secondary remove-link" (click)="set(f.name, undefined)">{{ 'pageconfig.removeButton' | t }}</button>
            } @else {
              <button type="button" class="secondary add-link" (click)="set(f.name, { labelKey: '', href: '/' })">
                {{ 'pageconfig.addButton' | t }}
              </button>
            }
          </fieldset>
        }
        @case ('links') {
          <fieldset [attr.data-field]="f.name">
            <legend>{{ 'pageconfig.field.' + f.name | t }}</legend>
            @for (l of links(f.name); track $index; let i = $index) {
              <div class="link">
                <label [for]="prefix() + '-' + f.name + i + '-label'">{{ 'pageconfig.field.labelKey' | t }}</label>
                <input [id]="prefix() + '-' + f.name + i + '-label'" class="label-key" [value]="l.labelKey"
                  (input)="setRow(f.name, i, 'labelKey', $any($event.target).value)" />
                @if (shownAs(l.labelKey); as shown) {
                  <p class="hint">{{ 'pageconfig.shownAs' | t }} <span data-value>{{ shown }}</span></p>
                }
                <label [for]="prefix() + '-' + f.name + i + '-href'">{{ 'pageconfig.field.href' | t }}</label>
                <input [id]="prefix() + '-' + f.name + i + '-href'" class="href" [value]="l.href"
                  [attr.aria-invalid]="invalid(f.name + '[' + i + '].href', f.name + '[' + i + ']')"
                  [attr.aria-describedby]="prefix() + '-' + f.name + i + '-err'" (input)="setRow(f.name, i, 'href', $any($event.target).value)" />
                <div [id]="prefix() + '-' + f.name + i + '-err'">
                  @for (p of problems(f.name + '[' + i + '].href', f.name + '[' + i + ']'); track p) {
                    <p class="err">{{ 'pageconfig.fieldProblem' | t }} <span data-value>{{ p }}</span></p>
                  }
                </div>
                <button type="button" class="secondary remove-link" (click)="removeRow(f.name, i)">{{ 'pageconfig.removeLink' | t }}</button>
              </div>
            }
            <button type="button" class="secondary add-link" (click)="addRow(f.name)">{{ 'pageconfig.addLink' | t }}</button>
          </fieldset>
        }
        @case ('metals') {
          <fieldset [attr.data-field]="f.name" [attr.aria-describedby]="prefix() + '-' + f.name + '-err'">
            <legend>{{ 'pageconfig.field.' + f.name | t }}</legend>
            @for (m of metals; track m) {
              <label class="choice">
                <input type="checkbox" [value]="m" [checked]="chosen(f.name).includes(m)" [attr.aria-invalid]="invalid(f.name)"
                  (change)="choose(f.name, m, $any($event.target).checked)" />
                {{ 'metal.' + m | t }}
              </label>
            }
            <div [id]="prefix() + '-' + f.name + '-err'">
              @for (p of problems(f.name); track p) {
                <p class="err">{{ 'pageconfig.fieldProblem' | t }} <span data-value>{{ p }}</span></p>
              }
            </div>
          </fieldset>
        }
        @case ('payouts') {
          <fieldset [attr.data-field]="f.name" [attr.aria-describedby]="prefix() + '-' + f.name + '-err'">
            <legend>{{ 'pageconfig.field.' + f.name | t }}</legend>
            @for (m of payouts; track m) {
              <label class="choice">
                <input type="checkbox" [value]="m" [checked]="chosen(f.name).includes(m)" [attr.aria-invalid]="invalid(f.name)"
                  (change)="choose(f.name, m, $any($event.target).checked)" />
                {{ 'payout.' + m | t }}
              </label>
            }
            <div [id]="prefix() + '-' + f.name + '-err'">
              @for (p of problems(f.name); track p) {
                <p class="err">{{ 'pageconfig.fieldProblem' | t }} <span data-value>{{ p }}</span></p>
              }
            </div>
          </fieldset>
        }
        @default {
          <label [for]="prefix() + '-' + f.name">{{ 'pageconfig.field.' + f.name | t }}</label>
          <input [id]="prefix() + '-' + f.name" [attr.data-field]="f.name" [value]="value(f.name)" [attr.aria-invalid]="invalid(f.name)"
            [attr.aria-describedby]="prefix() + '-' + f.name + '-err'" (input)="setText(f, $any($event.target).value)" />
          @if (f.name.endsWith('Key') && shownAs(value(f.name)); as shown) {
            <p class="hint">{{ 'pageconfig.shownAs' | t }} <span data-value>{{ shown }}</span></p>
          }
          <div [id]="prefix() + '-' + f.name + '-err'">
            @for (p of problems(f.name); track p) {
              <p class="err">{{ 'pageconfig.fieldProblem' | t }} <span data-value>{{ p }}</span></p>
            }
          </div>
          @if (f.kind === 'media' && media.enabled()) {
            <app-page-config-upload [inputId]="prefix() + '-' + f.name + '-file'" [label]="'pageconfig.upload.' + f.name"
              (uploaded)="set(f.name, $event)" />
          }
        }
      }
    }
  `,
  styles: `
    :host { display: block; }
    input, select { box-sizing: border-box; }
    fieldset { margin: 0.75rem 0 0; padding: 0.5rem; border: 1px solid #ccc; min-width: 0; }
    .link { padding-bottom: 0.75rem; margin-bottom: 0.5rem; border-bottom: 1px solid #ddd; }
    :host label.choice { display: flex; align-items: center; gap: 0.5rem; font-weight: 400; }
    :host label.choice input { display: inline-block; width: 1.5rem; height: 1.5rem; margin: 0; }
    .hint { margin: 0.25rem 0 0; font-size: 0.875rem; color: #555; overflow-wrap: anywhere; }
    .err { margin: 0.25rem 0 0; color: #b00020; overflow-wrap: anywhere; }
    [aria-invalid='true'] { border: 2px solid #b00020; }
  `,
})
export class PageConfigSectionComponent {
  readonly section = input.required<SectionConfig>();
  /** Where this section is in the document, as the validator names it. */
  readonly path = input.required<string>();
  readonly errors = input<string[]>([]);
  /** Starts every id in this form. */
  readonly prefix = input.required<string>();
  readonly changed = output<SectionConfig>();

  readonly metals = METALS;
  readonly payouts = PAYOUT_TYPES;
  readonly fields = computed(() => fieldsOf(this.section().type));
  readonly variants = computed(() => VARIANTS[this.section().type]);
  private readonly words = inject(TranslationService);
  readonly media = inject(PageConfigMediaApi);

  private props(): Record<string, unknown> {
    return this.section().props as unknown as Record<string, unknown>;
  }

  value = (name: string): string => (this.props()[name] as string | undefined) ?? '';
  link = (name: string): LinkConfig | undefined => this.props()[name] as LinkConfig | undefined;
  links = (name: string): LinkConfig[] => (this.props()[name] as LinkConfig[] | undefined) ?? [];
  chosen = (name: string): string[] => (this.props()[name] as string[] | undefined) ?? [];

  /** The built in words a text key stands for, or nothing when the text is shown as typed. */
  shownAs(key: string): string {
    const words = this.words.translate(key);
    return words === key ? '' : words;
  }

  problems(...names: string[]): string[] {
    return names.flatMap((n) => problemsAt(this.errors(), `${this.path()}.props.${n}`));
  }

  invalid(...names: string[]): 'true' | null {
    return this.problems(...names).length ? 'true' : null;
  }

  setVariant(variant: string): void {
    this.changed.emit({ ...this.section(), variant } as SectionConfig);
  }

  set(name: string, value: unknown): void {
    const props = { ...this.props() };
    if (value === undefined) delete props[name];
    else props[name] = value;
    this.changed.emit({ ...this.section(), props } as unknown as SectionConfig);
  }

  /** An emptied optional field is left out of the document. */
  setText(field: Field, value: string): void {
    this.set(field.name, field.optional && !value ? undefined : value);
  }

  setLink(name: string, key: keyof LinkConfig, value: string): void {
    this.set(name, { ...this.link(name)!, [key]: value });
  }

  setRow(name: string, at: number, key: keyof LinkConfig, value: string): void {
    this.set(name, this.links(name).map((l, i) => (i === at ? { ...l, [key]: value } : l)));
  }

  addRow(name: string): void {
    this.set(name, [...this.links(name), { labelKey: '', href: '/' }]);
  }

  removeRow(name: string, at: number): void {
    this.set(name, this.links(name).filter((_, i) => i !== at));
  }

  choose(name: string, value: string, on: boolean): void {
    const rest = this.chosen(name).filter((v) => v !== value);
    this.set(name, on ? [...rest, value] : rest);
  }
}
