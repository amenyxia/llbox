import * as S from "@radix-ui/react-select";
import { Check, ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";

export type Option = { value: string; label: string; hint?: string; disabled?: boolean };

/** A styled single-select. Empty string values aren't allowed by Radix; use a sentinel. */
export function Select({
  value,
  onChange,
  options,
  placeholder = "Choose…",
  className,
  id,
  disabled,
  "aria-label": ariaLabel,
}: {
  value: string | undefined;
  onChange: (v: string) => void;
  options: Option[];
  placeholder?: string;
  className?: string;
  id?: string;
  disabled?: boolean;
  "aria-label"?: string;
}) {
  return (
    <S.Root value={value || undefined} onValueChange={onChange} disabled={disabled}>
      <S.Trigger
        id={id}
        aria-label={ariaLabel}
        className={cn(
          "inline-flex h-9 w-full min-w-0 items-center justify-between gap-2 rounded-[3px] border border-line bg-surface px-3 text-left [&>span]:truncate",
          "hover:border-line-strong focus:border-accent focus:ring-3 focus:ring-accent/15 focus:outline-none data-[placeholder]:text-faint disabled:opacity-60",
          className,
        )}
      >
        <S.Value placeholder={placeholder} />
        <S.Icon>
          <ChevronDown className="size-4 text-muted" />
        </S.Icon>
      </S.Trigger>
      <S.Portal>
        <S.Content
          position="popper"
          sideOffset={6}
          collisionPadding={8}
          className="z-50 max-w-[calc(100vw-1rem)] max-h-[min(20rem,var(--radix-select-content-available-height))] min-w-(--radix-select-trigger-width) overflow-hidden rounded-[4px] border border-line bg-surface shadow-pop data-[state=open]:animate-in"
        >
          <S.Viewport className="p-1">
            {options.map((o) => (
              <S.Item
                key={o.value}
                value={o.value}
                disabled={o.disabled}
                className="relative flex min-h-8 pointer-coarse:min-h-10 cursor-default items-center rounded-[2px] py-1.5 pr-2 pl-7 text-[13px] outline-none select-none data-[disabled]:opacity-50 data-[highlighted]:bg-raised"
              >
                <S.ItemIndicator className="absolute left-2">
                  <Check className="size-3.5 text-accent" />
                </S.ItemIndicator>
                <div className="min-w-0 break-words">
                  <S.ItemText>{o.label}</S.ItemText>
                  {o.hint ? <div className="text-xs text-muted">{o.hint}</div> : null}
                </div>
              </S.Item>
            ))}
          </S.Viewport>
        </S.Content>
      </S.Portal>
    </S.Root>
  );
}
