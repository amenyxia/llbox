import type { ReactNode } from "react";
import { Info, Lightbulb, TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Code } from "@/components/ui/misc";
import { CopyButton } from "../shared/copy";

export type DocTopic =
  | "overview"
  | "models"
  | "engines"
  | "files"
  | "activity"
  | "access"
  | "network"
  | "settings"
  | "api";

export type SubdocDef = {
  id: string;
  title: string;
  summary: string;
  keywords: string[];
  render: () => ReactNode;
};

export type TopicDef = {
  id: DocTopic;
  title: string;
  summary: string;
  keywords: string[];
  icon: ReactNode;
  appRoute?: { to: string; label: string };
  subdocs: SubdocDef[];
};

export function Section({
  title,
  description,
  badge,
  children,
}: {
  title: string;
  description?: string;
  badge?: string;
  children: ReactNode;
}) {
  return (
    <Card>
      <CardHeader
        title={
          <span className="inline-flex flex-wrap items-center gap-2">
            <span>{title}</span>
            {badge ? <Badge tone="accent">{badge}</Badge> : null}
          </span>
        }
        description={description}
      />
      <CardBody className="space-y-3.5 text-[13.5px] leading-relaxed text-fg/90">{children}</CardBody>
    </Card>
  );
}

export function BulletList({ items }: { items: { label: string; text: ReactNode }[] }) {
  return (
    <ul className="space-y-2">
      {items.map((it) => (
        <li key={it.label} className="flex gap-2.5">
          <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-accent" />
          <div className="min-w-0 break-words">
            <span className="font-medium text-fg">{it.label}:</span> <span className="text-muted">{it.text}</span>
          </div>
        </li>
      ))}
    </ul>
  );
}

export function StepList({ steps }: { steps: { title: string; body: ReactNode }[] }) {
  return (
    <ol className="space-y-2.5">
      {steps.map((step, i) => (
        <li key={step.title} className="flex items-start gap-3 rounded-[3px] border border-line bg-raised/35 px-3.5 py-2.5">
          <Badge tone="accent" className="mt-0.5 shrink-0 tabular">
            {i + 1}
          </Badge>
          <div className="min-w-0 space-y-0.5">
            <div className="text-[13px] font-semibold text-fg">{step.title}</div>
            <div className="text-[12.5px] leading-relaxed text-muted">{step.body}</div>
          </div>
        </li>
      ))}
    </ol>
  );
}

export function GlossaryGrid({ items }: { items: { term: string; meaning: ReactNode }[] }) {
  return (
    <div className="grid gap-2.5 sm:grid-cols-2">
      {items.map((it) => (
        <div key={it.term} className="rounded-[3px] border border-line bg-raised/35 px-3.5 py-2.5">
          <div className="text-[13px] font-semibold text-fg">{it.term}</div>
          <div className="mt-0.5 text-[12.5px] leading-relaxed text-muted">{it.meaning}</div>
        </div>
      ))}
    </div>
  );
}

export function Callout({
  tone = "info",
  title,
  children,
}: {
  tone?: "info" | "tip" | "warn";
  title: string;
  children: ReactNode;
}) {
  const styles = {
    info: "border-accent/25 bg-accent-soft/60",
    tip: "border-ok/25 bg-ok-soft/60",
    warn: "border-warn/30 bg-warn-soft/70",
  }[tone];
  const icon = {
    info: <Info className="mt-0.5 size-4 shrink-0 text-accent" />,
    tip: <Lightbulb className="mt-0.5 size-4 shrink-0 text-ok" />,
    warn: <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warn" />,
  }[tone];
  return (
    <div className={cn("flex items-start gap-2.5 rounded-[3px] border px-3.5 py-2.5 text-[13px]", styles)}>
      {icon}
      <div className="min-w-0 space-y-0.5">
        <div className="font-medium text-fg">{title}</div>
        <div className="leading-relaxed text-muted">{children}</div>
      </div>
    </div>
  );
}

export function CodeBlock({ title, code }: { title?: string; code: string }) {
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        {title ? <span className="text-xs font-medium text-muted">{title}</span> : <span />}
        <CopyButton text={code} />
      </div>
      <Code className="whitespace-pre break-normal">{code}</Code>
    </div>
  );
}

export function Shortcut({ keys, label }: { keys: ReactNode; label: string }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-[3px] border border-line bg-raised/50 px-3 py-2">
      <span className="text-[13px] text-muted">{label}</span>
      <span className="inline-flex items-center gap-1">{keys}</span>
    </div>
  );
}
