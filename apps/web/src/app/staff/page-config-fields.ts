import { LinkConfig, Metal, METALS, PayoutType, PAYOUT_TYPES, SectionConfig, SectionType, VARIANTS } from '@digigold/config-schema';

/**
 * The form of every section, one entry per property of the schema's types: a property added to a section, or one that
 * changes its type, does not compile here until it has a matching field.
 */
type Base<T> = [T] extends [LinkConfig]
  ? 'link'
  : [T] extends [LinkConfig[]]
    ? 'links'
    : [T] extends [Metal[]]
      ? 'metals'
      : [T] extends [PayoutType[]]
        ? 'payouts'
        : [T] extends [string]
          ? 'text' | 'media'
          : never;
/** A trailing `?` marks a property that can be left out. */
type Kind<T> = undefined extends T ? `${Base<Exclude<T, undefined>>}?` : Base<T>;
type Props<K extends SectionType> = Extract<SectionConfig, { type: K }>['props'];
export type FieldKind = Base<string> | 'link' | 'links' | 'metals' | 'payouts';

const FIELDS: { [K in SectionType]: { [P in keyof Props<K>]-?: Kind<Props<K>[P]> } } = {
  header: { brandName: 'text', logoUrl: 'media?', links: 'links' },
  hero: { titleKey: 'text', subtitleKey: 'text?', imageUrl: 'media?', cta: 'link?' },
  footer: { noteKey: 'text', links: 'links' },
  balance: { titleKey: 'text' },
  passbook: { titleKey: 'text' },
  buy: { titleKey: 'text', metals: 'metals' },
  sip: { titleKey: 'text', metals: 'metals' },
  withdrawal: { titleKey: 'text', metals: 'metals', payoutTypes: 'payouts' },
};

export interface Field {
  name: string;
  kind: FieldKind;
  optional: boolean;
}

export const SECTION_TYPES = Object.keys(VARIANTS) as SectionType[];

export function fieldsOf(type: SectionType): Field[] {
  return Object.entries(FIELDS[type] as Record<string, string>).map(([name, kind]) => ({
    name,
    kind: kind.replace('?', '') as FieldKind,
    optional: kind.endsWith('?'),
  }));
}

/** A section as it is added: valid as it stands, with the built in texts. */
export function newSection(type: SectionType, brandName: string): SectionConfig {
  const metals = [...METALS];
  const props: { [K in SectionType]: Props<K> } = {
    header: { brandName, links: [] },
    hero: { titleKey: 'hero.title' },
    footer: { noteKey: 'footer.note', links: [] },
    balance: { titleKey: 'balance.title' },
    passbook: { titleKey: 'passbook.title' },
    buy: { titleKey: 'buy.title', metals },
    sip: { titleKey: 'sip.title', metals },
    withdrawal: { titleKey: 'withdrawal.title', metals, payoutTypes: [...PAYOUT_TYPES] },
  };
  return { type, variant: VARIANTS[type][0], props: props[type] } as SectionConfig;
}
