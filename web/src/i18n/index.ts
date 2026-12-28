/** ARTEX BB uses English UI text independently of browser or saved preferences. */
export const locale = "en";
export const intlLocale = "en-US";
export const direction = "ltr";

export type TVars = Record<string, string | number>;

/** Format an English UI label without translating its text or substitutions. */
export function t(label: string, vars?: TVars): string {
  if (!vars) return label;
  return label.replace(/\{(\w+)\}/g, (match, name: string) => (Object.hasOwn(vars, name) ? String(vars[name]) : match));
}
