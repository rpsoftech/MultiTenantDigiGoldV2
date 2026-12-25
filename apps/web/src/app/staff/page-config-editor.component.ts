import {
  afterNextRender,
  Component,
  computed,
  ElementRef,
  inject,
  Injector,
  input,
  linkedSignal,
  output,
  signal,
  untracked,
} from '@angular/core';
import { SectionConfig, SectionType, TenantConfig } from '@digigold/config-schema';
import { TranslatePipe, TranslationService } from '../i18n/translate.pipe';
import { hasProblems, Item, itemPaths, move, newItem, toItems, toPage } from './page-config-draft';
import { newSection, SECTION_TYPES } from './page-config-fields';
import { PageConfigSectionComponent } from './page-config-section.component';

/** How close to the edge of the window a dragged section starts to scroll it. */
const EDGE = 48;

/** The sections of one page: add, remove, reorder, hide and edit them. It changes the draft only. */
@Component({
  selector: 'app-page-config-editor',
  imports: [TranslatePipe, PageConfigSectionComponent],
  template: `
    @if (!items().length) {
      <p>{{ 'pageconfig.noSections' | t }}</p>
    }
    <ol class="sections">
      @for (it of items(); track it.id; let i = $index) {
        <li [attr.data-id]="it.id" [attr.data-type]="it.section.type" [class.is-hidden]="it.hidden"
          [class.dragged]="drag()?.from === i" [class.drop-before]="dropsBefore(i)" [class.drop-after]="dropsAfter(i)">
          <div class="head">
            <span class="handle" aria-hidden="true" (pointerdown)="dragStart($event, i)" (pointermove)="dragMove($event)"
              (pointerup)="dragEnd()" (pointercancel)="drag.set(null)">⠿</span>
            <h3 [id]="'sec-' + it.id">{{ 'pageconfig.type.' + it.section.type | t }}</h3>
            @if (it.hidden) {
              <span class="badge">{{ 'pageconfig.hiddenBadge' | t }}</span>
            }
          </div>
          <div class="actions">
            <button type="button" class="secondary up" [attr.aria-describedby]="'sec-' + it.id" [disabled]="i === 0"
              (click)="step(i, -1)">{{ 'pageconfig.moveUp' | t }}</button>
            <button type="button" class="secondary down" [attr.aria-describedby]="'sec-' + it.id" [disabled]="i === items().length - 1"
              (click)="step(i, 1)">{{ 'pageconfig.moveDown' | t }}</button>
            <button type="button" class="secondary hide" [attr.aria-describedby]="'sec-' + it.id" (click)="toggleHidden(it)">
              {{ (it.hidden ? 'pageconfig.showSection' : 'pageconfig.hideSection') | t }}
            </button>
            <button type="button" class="secondary remove" [attr.aria-describedby]="'sec-' + it.id" (click)="remove(it)">
              {{ 'pageconfig.remove' | t }}
            </button>
            <button type="button" class="open" [attr.aria-describedby]="'sec-' + it.id" [attr.aria-expanded]="isOpen(it, i)"
              (click)="toggleOpen(it.id)">{{ 'pageconfig.edit' | t }}</button>
          </div>
          @if (isOpen(it, i)) {
            <app-page-config-section [section]="it.section" [path]="paths()[i]!" [errors]="errors()" [prefix]="'s' + it.id"
              (changed)="replace(it.id, $event)" />
          }
        </li>
      }
    </ol>
    <label for="add-type">{{ 'pageconfig.sectionType' | t }}</label>
    <select id="add-type" #type>
      @for (s of types; track s) {
        <option [value]="s">{{ 'pageconfig.type.' + s | t }}</option>
      }
    </select>
    <button type="button" class="add" (click)="add($any(type.value))">{{ 'pageconfig.add' | t }}</button>
    <p class="sr-only spoken" aria-live="polite" data-value>{{ spoken() }}</p>
  `,
  styles: `
    :host { display: block; }
    .sections { list-style: none; margin: 0; padding: 0; }
    li { border: 1px solid #ccc; border-radius: 4px; padding: 0.5rem; margin-top: 0.5rem; }
    li.is-hidden { border-style: dashed; background: #f4f4f4; }
    li.dragged { opacity: 0.5; }
    li.drop-before { border-top: 4px solid #1a5fb4; }
    li.drop-after { border-bottom: 4px solid #1a5fb4; }
    .head { display: flex; align-items: center; gap: 0.5rem; }
    h3 { margin: 0; font-size: 1rem; }
    .handle { display: inline-flex; justify-content: center; align-items: center; width: 2.75rem; height: 2.75rem; cursor: grab; touch-action: none; user-select: none; font-size: 1.5rem; }
    .badge { font-size: 0.875rem; border: 1px solid #555; border-radius: 4px; padding: 0 0.35rem; }
    .actions { display: flex; flex-wrap: wrap; gap: 0.5rem; }
    .actions button { margin: 0; padding: 0.4rem 0.6rem; }
  `,
  host: { '(document:keydown.escape)': 'drag.set(null)' },
})
export class PageConfigEditorComponent {
  readonly config = input.required<TenantConfig>();
  readonly page = input.required<string>();
  /** Changes when the draft was replaced from outside: loaded, restored or edited as JSON. */
  readonly revision = input(0);
  readonly errors = input<string[]>([]);
  readonly changed = output<TenantConfig>();

  readonly types = SECTION_TYPES;
  /** The page's sections. This screen is the only writer between two revisions, so it keeps them itself. */
  readonly items = linkedSignal<string, Item[]>({
    source: () => `${this.revision()} ${this.page()}`,
    computation: () => untracked(() => toItems(this.config().pages[this.page()])),
  });
  readonly paths = computed(() => itemPaths(this.page(), this.items()));
  readonly opened = signal<ReadonlySet<number>>(new Set());
  readonly drag = signal<{ from: number; to: number } | null>(null);
  /** What a screen reader hears after a change that is otherwise only seen. */
  readonly spoken = signal('');
  private readonly host: ElementRef<HTMLElement> = inject(ElementRef);
  private readonly injector = inject(Injector);
  private readonly words = inject(TranslationService);

  isOpen(item: Item, at: number): boolean {
    return this.opened().has(item.id) || hasProblems(this.errors(), this.paths()[at]!);
  }

  toggleOpen(id: number): void {
    const next = new Set(this.opened());
    if (!next.delete(id)) next.add(id);
    this.opened.set(next);
  }

  /** A card being typed into stays open, also when the last problem in it goes. */
  replace(id: number, section: SectionConfig): void {
    this.opened.update((o) => new Set(o).add(id));
    this.commit(this.items().map((it) => (it.id === id ? { ...it, section } : it)));
  }

  /** Move up or down with a button, and keep the focus on the section that moved. */
  step(from: number, by: -1 | 1): void {
    const { id } = this.items()[from]!;
    this.moveTo(from, from + by);
    // At an end that button is disabled, so the focus goes to the one that goes back.
    const [same, back] = by < 0 ? ['.up', '.down'] : ['.down', '.up'];
    this.focus(`li[data-id="${id}"] ${same}:not(:disabled)`, `li[data-id="${id}"] ${back}`);
  }

  toggleHidden(item: Item): void {
    this.commit(this.items().map((it) => (it.id === item.id ? { ...it, hidden: !it.hidden } : it)));
    this.say(item.hidden ? 'pageconfig.spoken.shown' : 'pageconfig.spoken.hidden', item);
  }

  remove(item: Item): void {
    this.commit(this.items().filter((it) => it.id !== item.id));
    this.say('pageconfig.spoken.removed', item);
    this.focus('#add-type');
  }

  add(type: SectionType): void {
    const brand = Object.values(this.config().pages)
      .flatMap((p) => p.sections)
      .find((s) => s.type === 'header')?.props.brandName;
    const item = newItem(newSection(type, brand ?? this.words.translate('pageconfig.newBrand')));
    this.opened.update((o) => new Set(o).add(item.id));
    this.commit([...this.items(), item]);
    this.say('pageconfig.spoken.added', item);
  }

  // Dragging uses pointer events, which mouse, pen and touch all send. Nothing moves until the pointer is let go, so
  // the handle that holds the pointer stays where it is in the page.
  dragStart(e: PointerEvent, at: number): void {
    if (e.button > 0) return;
    e.preventDefault();
    (e.target as HTMLElement).setPointerCapture?.(e.pointerId);
    this.drag.set({ from: at, to: at });
  }

  dragMove(e: PointerEvent): void {
    const d = this.drag();
    if (!d) return;
    // The new place is the number of other sections whose middle is above the pointer.
    const rows = [...this.host.nativeElement.querySelectorAll('li[data-id]')];
    const to = rows.filter((row, i) => {
      const box = row.getBoundingClientRect();
      return i !== d.from && box.top + box.height / 2 < e.clientY;
    }).length;
    this.drag.set({ from: d.from, to });
    if (e.clientY < EDGE) window.scrollBy(0, -16);
    else if (e.clientY > window.innerHeight - EDGE) window.scrollBy(0, 16);
  }

  dragEnd(): void {
    const d = this.drag();
    this.drag.set(null);
    if (d && d.from !== d.to) this.moveTo(d.from, d.to);
  }

  dropsBefore(i: number): boolean {
    const d = this.drag();
    return !!d && d.to === i && d.to < d.from;
  }

  dropsAfter(i: number): boolean {
    const d = this.drag();
    return !!d && d.to === i && d.to > d.from;
  }

  private moveTo(from: number, to: number): void {
    const item = this.items()[from]!;
    this.commit(move(this.items(), from, to));
    this.say('pageconfig.spoken.moved', item, to + 1);
  }

  private say(key: string, item: Item, place = 0): void {
    this.spoken.set(
      this.words
        .translate(key)
        .replace('{name}', this.words.translate(`pageconfig.type.${item.section.type}`))
        .replace('{place}', String(place))
        .replace('{total}', String(this.items().length)),
    );
  }

  /** Focuses the first of these that is on screen after the change is drawn. */
  private focus(...selectors: string[]): void {
    const find = (s: string) => this.host.nativeElement.querySelector<HTMLElement>(s);
    afterNextRender(() => selectors.map(find).find((el) => el)?.focus(), { injector: this.injector });
  }

  private commit(items: Item[]): void {
    this.items.set(items);
    const config = this.config();
    const page = this.page();
    this.changed.emit({ ...config, pages: { ...config.pages, [page]: toPage(config.pages[page], items) } });
  }
}
