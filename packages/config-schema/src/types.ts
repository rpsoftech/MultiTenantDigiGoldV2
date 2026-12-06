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

export type SectionConfig = HeaderSection | HeroSection | FooterSection;
export type SectionType = SectionConfig['type'];

export interface ThemeConfig {
  primaryColor: string;
  backgroundColor: string;
  textColor: string;
}

export interface PageConfig {
  sections: SectionConfig[];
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
};
