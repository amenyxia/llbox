import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowLeft, ArrowRight, BookOpen, ExternalLink, Search, Sparkles, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { buttonClass } from "@/components/ui/button";
import { PageHeader } from "@/components/ui/misc";
import { type DocTopic, type TopicDef } from "./shared";
import { CORE_TOPICS } from "./topics-core";
import { OPS_TOPICS } from "./topics-ops";

export type { DocTopic } from "./shared";

const TOPICS: TopicDef[] = [...CORE_TOPICS, ...OPS_TOPICS];
const TOPIC_MAP = new Map<string, TopicDef>(TOPICS.map((t) => [t.id, t]));

function DocsSearchInput({
  value,
  onChange,
  className,
}: {
  value: string;
  onChange: (value: string) => void;
  className?: string;
}) {
  return (
    <div className={cn("relative", className)}>
      <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-faint" />
      <input
        type="search"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder="Search docs…"
        aria-label="Search docs"
        className={cn(
          "h-8 w-full rounded-[3px] border border-line bg-raised/40 pr-7 pl-8 text-[12.5px] text-fg placeholder:text-faint transition-colors",
          "hover:border-line-strong focus:border-accent focus:bg-surface focus:outline-none focus:ring-2 focus:ring-accent/20",
        )}
      />
      {value ? (
        <button
          type="button"
          onClick={() => onChange("")}
          aria-label="Clear search"
          className="absolute top-1/2 right-1.5 inline-flex size-5 -translate-y-1/2 items-center justify-center rounded-[2px] text-faint transition-colors hover:bg-raised hover:text-fg"
        >
          <X className="size-3.5" />
        </button>
      ) : null}
    </div>
  );
}

export function DocsPage({ topic }: { topic?: string }) {
  const [query, setQuery] = useState("");
  const activeId: DocTopic = topic && TOPIC_MAP.has(topic) ? (topic as DocTopic) : "overview";
  const unknownTopic = Boolean(topic && !TOPIC_MAP.has(topic));
  const currentIndex = TOPICS.findIndex((t) => t.id === activeId);
  const current = TOPICS[currentIndex];
  const prev = currentIndex > 0 ? TOPICS[currentIndex - 1] : null;
  const next = currentIndex < TOPICS.length - 1 ? TOPICS[currentIndex + 1] : null;

  const filteredTopics = useMemo(() => {
    const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    if (terms.length === 0) return TOPICS;
    return TOPICS.filter((t) => {
      const haystack = `${t.title} ${t.summary} ${t.keywords.join(" ")}`.toLowerCase();
      return terms.every((term) => haystack.includes(term));
    });
  }, [query]);

  return (
    <div>
      <PageHeader
        title={
          <span className="inline-flex items-center gap-2.5">
            <BookOpen className="size-5 text-accent" />
            Documentation
          </span>
        }
        description="Practical reference for first-time setups, presets, services, multi-GPU mesh routing, and APIs."
        actions={
          current.appRoute ? (
            <Link to={current.appRoute.to} className={buttonClass("outline", "sm")}>
              {current.appRoute.label}
              <ExternalLink className="size-3.5" />
            </Link>
          ) : (
            <Link to="/access" className={buttonClass("outline", "sm")}>
              <Sparkles className="size-3.5" />
              Create API key
            </Link>
          )
        }
      />

      {/* Mobile topic search + strip */}
      <div className="mb-4 space-y-2 lg:hidden">
        <DocsSearchInput value={query} onChange={setQuery} />
        <div className="flex gap-1.5 overflow-x-auto pb-1" role="navigation" aria-label="Documentation topics">
          {filteredTopics.length > 0 ? (
            filteredTopics.map((t) => {
              const on = t.id === activeId;
              return (
                <Link
                  key={t.id}
                  to="/docs/$topic"
                  params={{ topic: t.id }}
                  className={cn(
                    "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-[3px] border px-2.5 text-[13px] font-medium transition-colors [&_svg]:size-3.5",
                    on ? "border-accent bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:text-fg",
                  )}
                >
                  {t.icon}
                  {t.title}
                </Link>
              );
            })
          ) : (
            <div className="flex h-8 items-center gap-2 rounded-[3px] border border-line bg-surface px-2.5 text-[12.5px] text-muted">
              <span>No matching topics</span>
              <button type="button" onClick={() => setQuery("")} className="text-accent hover:underline">
                Reset
              </button>
            </div>
          )}
        </div>
      </div>

      <div className="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)]">
        {/* Desktop topic sidebar */}
        <nav aria-label="Documentation topics" className="hidden lg:block">
          <div className="sticky top-20 space-y-2 rounded-[3px] border border-line bg-surface p-2">
            <DocsSearchInput value={query} onChange={setQuery} />
            <div className="flex flex-col gap-0.5">
              {filteredTopics.length > 0 ? (
                filteredTopics.map((t) => {
                  const on = t.id === activeId;
                  return (
                    <Link
                      key={t.id}
                      to="/docs/$topic"
                      params={{ topic: t.id }}
                      aria-current={on ? "page" : undefined}
                      className={cn(
                        "flex h-8.5 items-center gap-2.5 rounded-r-[3px] rounded-l-none border-l-2 px-2.5 text-[13.5px] font-medium transition-colors [&_svg]:size-4",
                        on ? "border-accent bg-raised/70 text-fg" : "border-transparent text-muted hover:bg-raised/50 hover:text-fg",
                      )}
                    >
                      <span className={on ? "text-accent" : "text-muted"}>{t.icon}</span>
                      <span className="truncate">{t.title}</span>
                    </Link>
                  );
                })
              ) : (
                <div className="rounded-[3px] border border-line bg-raised/35 px-2.5 py-2 text-[12.5px] text-muted">
                  <div>No matching topics.</div>
                  <button type="button" onClick={() => setQuery("")} className="mt-1 text-xs font-medium text-accent hover:underline">
                    Clear search
                  </button>
                </div>
              )}
            </div>
          </div>
        </nav>

        {/* Main doc content */}
        <div className="min-w-0 space-y-4">
          {unknownTopic ? (
            <div className="rounded-[3px] border border-warn/40 bg-warn-soft px-4 py-2.5 text-[13px] text-fg">
              Unknown topic <code className="font-mono">{topic}</code> — showing <strong>Overview</strong> instead.
            </div>
          ) : null}

          <div className="flex flex-wrap items-baseline justify-between gap-2 border-b border-line pb-3">
            <div>
              <h2 className="text-lg font-semibold tracking-[-0.02em]">{current.title}</h2>
              <p className="mt-0.5 text-[13px] text-muted">{current.summary}</p>
            </div>
            <Badge tone="neutral" className="font-mono">
              /docs/{current.id}
            </Badge>
          </div>

          <div className="space-y-4">{current.render()}</div>

          <div className="flex items-center justify-between gap-3 border-t border-line pt-4">
            {prev ? (
              <Link to="/docs/$topic" params={{ topic: prev.id }} className={buttonClass("ghost", "sm")}>
                <ArrowLeft />
                {prev.title}
              </Link>
            ) : (
              <span />
            )}
            {next ? (
              <Link to="/docs/$topic" params={{ topic: next.id }} className={buttonClass("ghost", "sm")}>
                {next.title}
                <ArrowRight />
              </Link>
            ) : null}
          </div>
        </div>
      </div>
    </div>
  );
}

export function DocsTopicPage({ id }: { id: string }) {
  return <DocsPage topic={id} />;
}
