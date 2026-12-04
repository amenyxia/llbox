import { useEffect, useState } from "react";

/**
 * Returns `value` after it has stopped changing for `ms` milliseconds.
 * Pass a stable primitive `key` when `value` is an object/array literal.
 */
export function useDebounced<T>(value: T, ms: number, key?: string): T {
  const [v, setV] = useState(value);
  const dep = key ?? value;
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [dep, ms]);
  return v;
}
