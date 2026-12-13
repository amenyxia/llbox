import { forwardRef, type ButtonHTMLAttributes } from "react";
import { Loader2 } from "lucide-react";
import { cn } from "@/lib/utils";

type Variant = "primary" | "secondary" | "ghost" | "danger" | "outline";
type Size = "sm" | "md" | "icon" | "icon-sm";

const variants: Record<Variant, string> = {
  primary: "bg-accent text-accent-fg hover:brightness-108 active:brightness-95",
  secondary: "bg-raised text-fg hover:bg-line/70 active:bg-line",
  outline: "border border-line bg-surface text-fg hover:border-line-strong hover:bg-raised/70",
  ghost: "text-muted hover:text-fg hover:bg-raised",
  danger: "bg-bad text-bad-fg hover:brightness-108 active:brightness-95",
};
const sizes: Record<Size, string> = {
  sm: "h-7 pointer-coarse:min-h-9 px-2.5 text-[13px] gap-1.5 rounded-[3px]",
  md: "h-9 px-3.5 gap-2 rounded-[3px]",
  icon: "h-9 w-9 rounded-[3px]",
  "icon-sm": "h-7 w-7 pointer-coarse:min-h-9 pointer-coarse:min-w-9 rounded-[3px]",
};

/** Button styling for elements that aren't buttons (e.g. a router Link or <a>). */
export const buttonClass = (variant: Variant = "secondary", size: Size = "md", className?: string) =>
  cn(
    "inline-flex shrink-0 items-center justify-center font-medium whitespace-nowrap transition-[background,border-color,filter,color] select-none [&_svg]:size-4 [&_svg]:shrink-0",
    variants[variant],
    sizes[size],
    className,
  );

export type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: Variant;
  size?: Size;
  loading?: boolean;
};

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = "secondary", size = "md", loading, disabled, className, children, type = "button", ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type={type}
      disabled={disabled || loading}
      className={cn(
        "inline-flex shrink-0 items-center justify-center font-medium whitespace-nowrap transition-[background,border-color,filter,color] select-none",
        "disabled:pointer-events-none disabled:opacity-50 [&_svg]:size-4 [&_svg]:shrink-0",
        variants[variant],
        sizes[size],
        className,
      )}
      {...rest}
    >
      {loading ? <Loader2 className="animate-spin" /> : null}
      {children}
    </button>
  );
});
