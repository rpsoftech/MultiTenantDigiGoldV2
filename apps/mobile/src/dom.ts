import { t } from './i18n';

/** Small builders. Text is only ever set as text, never as markup. */
export function element<K extends keyof HTMLElementTagNameMap>(
  doc: Document,
  tag: K,
  text?: string,
  children: Node[] = [],
): HTMLElementTagNameMap[K] {
  const node = doc.createElement(tag);
  if (text !== undefined) node.textContent = text;
  node.append(...children);
  return node;
}

export function button(doc: Document, label: string, onClick: () => unknown, type: 'button' | 'submit' = 'button') {
  const node = element(doc, 'button', label);
  node.type = type;
  if (type === 'button') node.addEventListener('click', () => void onClick());
  return node;
}

export function field(doc: Document, name: string, labelKey: string, attributes: Record<string, string> = {}) {
  const input = element(doc, 'input');
  input.name = name;
  for (const [key, value] of Object.entries(attributes)) input.setAttribute(key, value);
  return { input, label: element(doc, 'label', t(labelKey), [input]) };
}

export function choice(doc: Document, name: string, labelKey: string, options: [value: string, labelKey: string][]) {
  const select = element(doc, 'select');
  select.name = name;
  for (const [value, key] of options) {
    const option = element(doc, 'option', t(key));
    option.value = value;
    select.append(option);
  }
  return { select, label: element(doc, 'label', t(labelKey), [select]) };
}

/** A form that runs one submit at a time. */
export function form(doc: Document, children: Node[], submitLabel: string, onSubmit: () => Promise<void>) {
  const submit = button(doc, submitLabel, () => undefined, 'submit');
  const node = element(doc, 'form', undefined, [...children, submit]);
  node.noValidate = true;
  node.addEventListener('submit', (event) => {
    event.preventDefault();
    if (submit.disabled) return;
    submit.disabled = true;
    void onSubmit().finally(() => (submit.disabled = false));
  });
  return node;
}
