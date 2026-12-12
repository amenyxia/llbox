import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "@/lib/utils";

export function Card({
  variant = "section",
  className,
  ...rest
}: HTMLAttributes<HTMLDivElement> & { variant?: "section" | "panel" }) {
  return (
    <div
      className={cn(
        variant === "panel" ? "rounded-[3px] border border-line bg-surface" : "border-t border-line pt-4",
        className,
      )}
      {...rest}
    />
  );
}

export function CardHeader({
  title,
  description,
  actions,
  icon,
  className,
}: {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  icon?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex items-start justify-between gap-4 pb-3", className)}>
      <div className="flex min-w-0 flex-1 items-start gap-2.5">
        {icon ? <div className="mt-0.5 shrink-0 text-muted [&_svg]:size-4">{icon}</div> : null}
        <div className="min-w-0 flex-1">
          <h3 className="truncate text-[14px] font-semibold tracking-[-0.01em]">{title}</h3>
          {description ? <p className="mt-0.5 text-[13px] leading-snug text-muted">{description}</p> : null}
        </div>
      </div>
      {actions ? <div className="flex shrink-0 items-center gap-1.5">{actions}</div> : null}
    </div>
  );
}

export function CardBody({ className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("min-w-0", className)} {...rest} />;
}
