import { TenantConfig } from '@digigold/config-schema';
import { Api } from './api';
import { Screen } from './bootstrap';
import { checkouts, PaymentCheckout } from './checkout';
import { button, element } from './dom';
import { t } from './i18n';
import { Intent } from './intent';
import { PurchaseFlow } from './purchase';
import { home, render } from './render';
import { balance } from './screens/balance';
import { buy } from './screens/buy';
import { history } from './screens/history';
import { invoices } from './screens/invoices';
import { kyc } from './screens/kyc';
import { lastPayment } from './screens/last-payment';
import { payments } from './screens/payments';
import { profile } from './screens/profile';
import { signIn } from './screens/sign-in';
import { sip } from './screens/sip';
import { support } from './screens/support';
import { withdraw } from './screens/withdraw';
import { Context, View } from './screens/context';

/** Always in sight. The rest are behind "More", so that the menu stays small on a narrow phone. */
const MAIN = ['home', 'buy', 'balance', 'history'] as const;
const MORE = ['payments', 'sip', 'withdraw', 'invoices', 'support', 'kyc', 'profile'] as const;
type Route = (typeof MAIN)[number] | (typeof MORE)[number];

const SCREENS: Record<Exclude<Route, 'home'>, { view: View; private: boolean }> = {
  balance: { view: balance, private: true },
  history: { view: history, private: true },
  payments: { view: payments, private: true },
  sip: { view: sip, private: true },
  buy: { view: buy, private: false },
  withdraw: { view: withdraw, private: true },
  invoices: { view: invoices, private: true },
  support: { view: support, private: true },
  kyc: { view: kyc, private: true },
  profile: { view: profile, private: true },
};

/**
 * The shop's pages with the customer screens in them. A newer page config only redraws the shop's own parts, so what
 * the customer was reading or typing stays.
 */
export class App {
  private route: Route = 'home';
  /** The screens before this one, for the back button. Home starts it afresh. */
  private trail: Route[] = [];
  /** Set by a screen that shows one thing in place of its list. */
  private inner: (() => void) | null = null;
  private config: TenantConfig | null = null;
  /** Savings plans are offered unless the server says they are not. */
  private sipEnabled = true;
  /** Kept across screens: a retry after a lost answer must reuse the key of the first try. */
  private readonly intents = { sip: new Intent(), withdraw: new Intent(), kyc: new Intent(), ticket: new Intent(), reply: new Intent() };
  private readonly doc: Document;
  /** Kept across screens too: coming back to a purchase must not start a second one. */
  private readonly purchase: PurchaseFlow;
  private parts: { top: HTMLElement; hero: HTMLElement; view: HTMLElement; bottom: HTMLElement; nav: HTMLElement } | null = null;
  private turn = 0;

  constructor(
    private readonly root: HTMLElement,
    private readonly api: Api,
    providers: Record<string, PaymentCheckout> = checkouts(root.ownerDocument),
    now: () => number = Date.now,
  ) {
    this.doc = root.ownerDocument;
    this.purchase = new PurchaseFlow(api, providers, now);
  }

  show(screen: Screen): void {
    if (screen.kind !== 'ready') {
      this.parts = null;
      this.config = null;
      render(this.root, screen);
      return;
    }
    this.config = screen.config;
    const sipEnabled = screen.sipEnabled !== false;
    const changed = sipEnabled !== this.sipEnabled;
    this.sipEnabled = sipEnabled;
    const mounted = this.parts !== null;
    this.parts ??= this.mount();
    this.drawShop();
    if (!mounted || changed) void this.open(this.route);
  }

  /** One step back. False when there is nowhere to go back to, and the app should close. */
  back(): boolean {
    if (!this.parts) return false;
    // The payment window lies over the app and has its own way out.
    if (this.purchase.paying) return true;
    const close = this.inner;
    if (close) {
      this.inner = null;
      close();
      return true;
    }
    if (this.route === 'home') return false;
    void this.open(this.trail.pop() ?? 'home', false);
    return true;
  }

  private mount(): NonNullable<App['parts']> {
    const part = (name: 'div' | 'nav') => element(this.doc, name);
    const parts = { top: part('div'), nav: part('nav'), hero: part('div'), view: part('div'), bottom: part('div') };
    this.root.replaceChildren(parts.top, parts.nav, parts.hero, parts.view, parts.bottom);
    return parts;
  }

  private drawShop(): void {
    if (!this.parts || !this.config) return;
    const sections = home(this.doc, this.config);
    this.parts.top.replaceChildren(...sections.filter((s) => s.tagName === 'HEADER'));
    this.parts.hero.replaceChildren(...sections.filter((s) => s.tagName === 'SECTION'));
    this.parts.bottom.replaceChildren(...sections.filter((s) => s.tagName === 'FOOTER'));
    this.parts.hero.hidden = this.route !== 'home';
  }

  private async open(route: Route, remember = true): Promise<void> {
    if (route === 'home') this.trail = [];
    else if (remember && route !== this.route) this.trail.push(this.route);
    this.route = route;
    this.inner = null;
    const turn = ++this.turn;
    const signedIn = await this.api.signedIn();
    const parts = this.parts;
    // A later tap, or a shop that went away, wins.
    if (turn !== this.turn || !parts) return;
    if (route === 'sip' && !this.sipEnabled) this.route = route = 'home';
    parts.hero.hidden = route !== 'home';

    this.drawMenu(signedIn);

    const current = this.turn;
    // A screen the customer has left must not pull them back to it.
    const again = () => void (current === this.turn && this.open(route));
    const context: Context = {
      doc: this.doc,
      api: this.api,
      intents: this.intents,
      purchase: this.purchase,
      signedOut: () => again(),
      go: (to) => void (current === this.turn && this.open(to)),
      deeper: (close) => void (current === this.turn && (this.inner = close)),
    };
    if (route === 'home') {
      // A payment the app was closed in the middle of is found here.
      parts.view.replaceChildren(...(signedIn ? [lastPayment(context)] : []));
      return;
    }
    const screen = SCREENS[route];
    parts.view.replaceChildren(screen.private && !signedIn ? signIn(context, again) : screen.view(context));
  }

  private drawMenu(signedIn: boolean): void {
    const link = (name: Route) => {
      const node = button(this.doc, t(`nav.${name}`), () => this.open(name));
      if (name === this.route) node.setAttribute('aria-current', 'page');
      return node;
    };
    const shown = (name: Route) => name !== 'sip' || this.sipEnabled;
    const rest = MORE.filter(shown).map(link);
    if (signedIn) rest.push(button(this.doc, t('nav.signOut'), () => this.signOut()));
    const summary = element(this.doc, 'summary', t('nav.more'));
    if ((MORE as readonly Route[]).includes(this.route)) summary.className = 'current';
    const more = element(this.doc, 'details', undefined, [summary, element(this.doc, 'div', undefined, rest)]);
    this.parts!.nav.replaceChildren(...MAIN.map(link), more);
  }

  private async signOut(): Promise<void> {
    // Before telling the server, which can take a while: a payment under way must not carry on meanwhile.
    for (const intent of Object.values(this.intents)) intent.done();
    this.purchase.reset();
    await this.api.signOut();
    await this.open('home');
  }
}

