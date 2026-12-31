/** Current version of the config document format. Bump on breaking changes and add a migration. */
export const CURRENT_SCHEMA_VERSION = 1;

export type HeaderVariant = 'classic' | 'centered' | 'minimal';
export type HeroVariant = 'banner' | 'split' | 'plain';
export type FooterVariant = 'columns' | 'simple';

export interface LinkConfig {
  /** Translation key for the label. */
  labelKey: string;
  href: string;
}

export interface HeaderSection {
  type: 'header';
  variant: HeaderVariant;
  props: { brandName: string; logoUrl?: string; links: LinkConfig[] };
}

export interface HeroSection {
  type: 'hero';
  variant: HeroVariant;
  props: {
    titleKey: string;
    subtitleKey?: string;
    imageUrl?: string;
    cta?: LinkConfig;
  };
}

export interface FooterSection {
  type: 'footer';
  variant: FooterVariant;
  props: { noteKey: string; links: LinkConfig[] };
}

export type Metal = 'gold' | 'silver';
export type PayoutType = 'cash' | 'coin' | 'ornament_rebate';

export type BalanceVariant = 'card' | 'compact';
export type PassbookVariant = 'list' | 'table';
export type BuyVariant = 'stacked' | 'split';
export type SipVariant = 'card' | 'plain';
export type WithdrawalVariant = 'steps' | 'plain';

/** Customer wallet balance. */
export interface BalanceSection {
  type: 'balance';
  variant: BalanceVariant;
  props: { titleKey: string };
}

/** Transaction history. */
export interface PassbookSection {
  type: 'passbook';
  variant: PassbookVariant;
  props: { titleKey: string };
}

/** Buy flow: live quote, lock countdown, confirm. */
export interface BuySection {
  type: 'buy';
  variant: BuyVariant;
  props: { titleKey: string; metals: Metal[] };
}

/** Savings plan (SIP) set-up and list. */
export interface SipSection {
  type: 'sip';
  variant: SipVariant;
  props: { titleKey: string; metals: Metal[] };
}

/** Redeem metal at the counter with a one time code. */
export interface WithdrawalSection {
  type: 'withdrawal';
  variant: WithdrawalVariant;
  props: { titleKey: string; metals: Metal[]; payoutTypes: PayoutType[] };
}

export type SectionConfig =
  | HeaderSection
  | HeroSection
  | FooterSection
  | BalanceSection
  | PassbookSection
  | BuySection
  | SipSection
  | WithdrawalSection;
export type SectionType = SectionConfig['type'];

export interface ThemeConfig {
  primaryColor: string;
  backgroundColor: string;
  textColor: string;
}

export interface PageConfig {
  sections: SectionConfig[];
  /**
   * Sections the owner hid. They are kept apart from `sections`, so nothing that renders a page has to know about
   * them, including apps installed before there was anything to hide.
   */
  hidden?: HiddenSection[];
}

export interface HiddenSection {
  /** Its place among all sections of the page, shown and hidden, counted from 0. */
  at: number;
  section: SectionConfig;
}

/** One versioned tenant configuration document. */
export interface TenantConfig {
  schemaVersion: number;
  theme: ThemeConfig;
  pages: Record<string, PageConfig>;
}

/** A stored, immutable snapshot of a config. */
export interface ConfigVersion {
  version: number;
  config: TenantConfig;
  createdAt: string;
}

export const VARIANTS: { [K in SectionType]: readonly string[] } = {
  header: ['classic', 'centered', 'minimal'],
  hero: ['banner', 'split', 'plain'],
  footer: ['columns', 'simple'],
  balance: ['card', 'compact'],
  passbook: ['list', 'table'],
  buy: ['stacked', 'split'],
  sip: ['card', 'plain'],
  withdrawal: ['steps', 'plain'],
};

export const METALS: readonly Metal[] = ['gold', 'silver'];
export const PAYOUT_TYPES: readonly PayoutType[] = ['cash', 'coin', 'ornament_rebate'];
