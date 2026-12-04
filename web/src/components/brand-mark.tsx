import { cn } from "@/lib/utils";

/** Geometric compute-rack mark shared between the shell, auth pages, and favicon. */
export function BrandMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" aria-hidden="true" className={cn("size-4", className)}>
      <rect x="3" y="4.5" width="18" height="3.6" rx="1.2" fill="currentColor" />
      <rect x="3" y="10.2" width="12.5" height="3.6" rx="1.2" fill="currentColor" fillOpacity="0.85" />
      <circle cx="19.2" cy="12" r="1.8" fill="currentColor" />
      <rect x="3" y="15.9" width="18" height="3.6" rx="1.2" fill="currentColor" fillOpacity="0.65" />
    </svg>
  );
}
