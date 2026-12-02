import { usePref } from "./prefs";

/**
 * The tab a person last had open on a page (kept with their preferences). A
 * saved tab that isn't available to them now (a feature turned off, a missing
 * permission) is ignored.
 */
export function useTabPref(page: string, first: string, available: string[]): [string, (v: string) => void] {
  const [saved, set] = usePref<string>(`tab.${page}`, first);
  return [available.includes(saved) ? saved : first, set];
}
