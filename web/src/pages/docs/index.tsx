import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowLeft, ArrowRight, BookOpen, ChevronDown, ChevronRight, ExternalLink, Search, Sparkles, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { buttonClass } from "@/components/ui/button";
import { PageHeader } from "@/components/ui/misc";
import { type DocTopic, type SubdocDef, type TopicDef } from "./shared";
import { CORE_TOPICS } from "./topics-core";
import { OPS_TOPICS } from "./topics-ops";

export type { DocTopic } from "./shared";

const TOPICS: TopicDef[] = [...CORE_TOPICS, ...OPS_TOPICS];
const TOPIC_MAP = new Map<string, TopicDef>(TOPICS.map((t) => [t.id, t]));

type FilteredEntry = {
  topic: TopicDef;
  subdocs: SubdocDef[];
};

function matchesTerms(text: string, terms: string[]): boolean {
  const lower = text.toLowerCase();
  return terms.every((term) => lower.includes(term));
}

function readSubFromUrl(): string | null {
  if (typeof window === "undefined") return null;
  return new URLSearchParams(window.location.search).get("sub");
}

function resolveSubId(topic: TopicDef, candidate: string | null | undefined): string {
  if (candidate && topic.subdocs.some((s) => s.id === candidate)) {
    return candidate;
  }
  return topic.subdocs[0]?.id ?? "";
}

function replaceSubQuery(subId: string) {
  if (typeof window === "undefined" || !subId) return;
  const url = new URL(window.location.href);
  url.searchParams.set("sub", subId);
  window.history.replaceState(window.history.state, "", `${url.pathname}${url.search}${url.hash}`);
}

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
        type="text"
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
  const current = TOPICS.find((t) => t.id === activeId) ?? TOPICS[0];

  const [subId, setSubId] = useState<string>(() => resolveSubId(current, readSubFromUrl()));
  const pendingSubRef = useRef<{ topicId: DocTopic; subId: string } | null>(null);
  const didMountRef = useRef(false);
  const mobileTopicsRef = useRef<HTMLDivElement>(null);
  const mobileSubdocsRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const pending = pendingSubRef.current;
    if (pending && pending.topicId === activeId) {
      pendingSubRef.current = null;
      const resolved = resolveSubId(current, pending.subId);
      setSubId(resolved);
      replaceSubQuery(resolved);
      window.scrollTo({ top: 0, behavior: "smooth" });
      didMountRef.current = true;
      return;
    }

    const fromUrl = readSubFromUrl();
    const resolved = resolveSubId(current, fromUrl);
    setSubId(resolved);
    if (fromUrl && fromUrl !== resolved) {
      replaceSubQuery(resolved);
    }
    if (didMountRef.current) {
      window.scrollTo({ top: 0, behavior: "smooth" });
    } else {
      didMountRef.current = true;
    }
  }, [activeId, current]);

  useEffect(() => {
    const onPopState = () => {
      setSubId(resolveSubId(current, readSubFromUrl()));
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, [current]);

  const activeSubdoc = current.subdocs.find((s) => s.id === subId) ?? current.subdocs[0];
  const activeSubId = activeSubdoc?.id ?? "";

  useEffect(() => {
    mobileTopicsRef.current?.querySelector<HTMLElement>('[data-active="true"]')?.scrollIntoView({ inline: "nearest", block: "nearest" });
  }, [activeId]);

  useEffect(() => {
    mobileSubdocsRef.current?.querySelector<HTMLElement>('[data-active="true"]')?.scrollIntoView({ inline: "nearest", block: "nearest" });
  }, [activeId, activeSubId]);

  const selectSubdoc = (nextSubId: string) => {
    const resolved = resolveSubId(current, nextSubId);
    setSubId(resolved);
    replaceSubQuery(resolved);
    window.scrollTo({ top: 0, behavior: "smooth" });
  };

  const hasQuery = query.trim().length > 0;

  const filteredEntries = useMemo<FilteredEntry[]>(() => {
    const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    if (terms.length === 0) {
      return TOPICS.map((t) => ({ topic: t, subdocs: t.subdocs }));
    }

    const results: FilteredEntry[] = [];
    for (const t of TOPICS) {
      const matchingSubdocs = t.subdocs.filter((s) =>
        matchesTerms(`${t.title} ${s.title} ${s.summary} ${s.keywords.join(" ")}`, terms),
      );
      if (matchingSubdocs.length > 0) {
        results.push({ topic: t, subdocs: matchingSubdocs });
        continue;
      }
      if (matchesTerms(`${t.title} ${t.summary} ${t.keywords.join(" ")}`, terms)) {
        results.push({ topic: t, subdocs: t.subdocs });
      }
    }
    return results;
  }, [query]);

  const flatSubdocs = useMemo(
    () => TOPICS.flatMap((t) => t.subdocs.map((s) => ({ topic: t, subdoc: s }))),
    [],
  );
  const activeFilteredEntry = filteredEntries.find((e) => e.topic.id === activeId);
  const mobileSubdocs = hasQuery ? (activeFilteredEntry?.subdocs ?? []) : current.subdocs;
  const showMobileSubdocs = hasQuery ? mobileSubdocs.length > 0 : current.subdocs.length > 1;
  const flatIndex = flatSubdocs.findIndex((item) => item.topic.id === current.id && item.subdoc.id === activeSubId);
  const prevEntry = flatIndex > 0 ? flatSubdocs[flatIndex - 1] : null;
  const nextEntry = flatIndex >= 0 && flatIndex < flatSubdocs.length - 1 ? flatSubdocs[flatIndex + 1] : null;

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

      {/* Mobile topic search + strips */}
      <div className="mb-4 space-y-2 lg:hidden">
        <DocsSearchInput value={query} onChange={setQuery} />
        <div
          ref={mobileTopicsRef}
          className="flex gap-2 overflow-x-auto pb-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
          role="navigation"
          aria-label="Documentation topics"
        >
          {filteredEntries.length > 0 ? (
            filteredEntries.map(({ topic: t, subdocs }) => {
              const on = t.id === activeId;
              return (
                <Link
                  key={t.id}
                  data-active={on ? "true" : undefined}
                  to="/docs/$topic"
                  params={{ topic: t.id }}
                  search={hasQuery && subdocs[0] ? ({ sub: subdocs[0].id } as never) : undefined}
                  onClick={(e) => {
                    if (t.id === activeId) {
                      e.preventDefault();
                      const target = hasQuery && subdocs[0] ? subdocs[0].id : t.subdocs[0]?.id;
                      if (target) selectSubdoc(target);
                    } else if (hasQuery && subdocs[0]) {
                      pendingSubRef.current = { topicId: t.id, subId: subdocs[0].id };
                    }
                  }}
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

        {showMobileSubdocs ? (
          <div
            ref={mobileSubdocsRef}
            className="mt-2 flex gap-2 overflow-x-auto pb-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
            role="navigation"
            aria-label="Topic sections"
          >
            {mobileSubdocs.map((s) => {
              const subOn = s.id === activeSubId;
              return (
                <button
                  key={s.id}
                  type="button"
                  data-active={subOn ? "true" : undefined}
                  onClick={() => selectSubdoc(s.id)}
                  aria-current={subOn ? "page" : undefined}
                  className={cn(
                    "inline-flex h-7 shrink-0 items-center rounded-[3px] border px-2.5 text-[12px] font-medium transition-colors",
                    subOn ? "border-accent bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:text-fg",
                  )}
                >
                  {s.title}
                </button>
              );
            })}
          </div>
        ) : null}
      </div>

      <div className="grid gap-6 lg:grid-cols-[240px_minmax(0,1fr)]">
        {/* Desktop topic -> subdoc sidebar tree */}
        <nav aria-label="Documentation topics" className="hidden lg:block">
          <div className="sticky top-20 rounded-[3px] border border-line bg-surface p-3">
            <DocsSearchInput value={query} onChange={setQuery} className="mb-3" />
            <div className="flex flex-col gap-1.5">
              {filteredEntries.length > 0 ? (
                filteredEntries.map(({ topic: t, subdocs }) => {
                  const on = t.id === activeId;
                  const showSubdocs = hasQuery ? subdocs.length > 0 : on && t.subdocs.length > 0;
                  const hasMultipleSubdocs = t.subdocs.length > 1;
                  return (
                    <div key={t.id}>
                      <Link
                        to="/docs/$topic"
                        params={{ topic: t.id }}
                        search={hasQuery && subdocs[0] ? ({ sub: subdocs[0].id } as never) : undefined}
                        aria-current={on && !hasMultipleSubdocs ? "page" : undefined}
                        onClick={(e) => {
                          if (t.id === activeId) {
                            e.preventDefault();
                            const target = hasQuery && subdocs[0] ? subdocs[0].id : t.subdocs[0]?.id;
                            if (target) selectSubdoc(target);
                          } else if (hasQuery && subdocs[0]) {
                            pendingSubRef.current = { topicId: t.id, subId: subdocs[0].id };
                          }
                        }}
                        className={cn(
                          "flex h-9 items-center gap-2.5 rounded-r-[3px] rounded-l-none border-l-2 px-3 text-[13.5px] font-medium transition-colors [&_svg]:size-4",
                          on ? "border-accent bg-raised/70 text-fg" : "border-transparent text-muted hover:bg-raised/50 hover:text-fg",
                        )}
                      >
                        <span className={on ? "text-accent" : "text-muted"}>{t.icon}</span>
                        <span className="min-w-0 flex-1 truncate">{t.title}</span>
                        {hasMultipleSubdocs ? (
                          <span className="shrink-0 text-faint [&_svg]:size-3.5">
                            {showSubdocs ? <ChevronDown /> : <ChevronRight />}
                          </span>
                        ) : null}
                      </Link>

                      {showSubdocs ? (
                        <div className="mt-1.5 mb-1 ml-3.5 flex flex-col gap-1 border-l border-line pl-2.5">
                          {subdocs.map((s) => {
                            const subOn = on && s.id === activeSubId;
                            if (on) {
                              return (
                                <button
                                  key={s.id}
                                  type="button"
                                  onClick={() => selectSubdoc(s.id)}
                                  aria-current={subOn ? "page" : undefined}
                                  className={cn(
                                    "flex w-full items-center rounded-r-[3px] rounded-l-none border-l-2 px-2.5 py-1.5 text-left text-[12.5px] leading-snug transition-colors",
                                    subOn
                                      ? "border-accent bg-raised/70 font-medium text-fg"
                                      : "border-transparent text-muted hover:bg-raised/50 hover:text-fg",
                                  )}
                                >
                                  <span className="truncate">{s.title}</span>
                                </button>
                              );
                            }
                            return (
                              <Link
                                key={s.id}
                                to="/docs/$topic"
                                params={{ topic: t.id }}
                                search={{ sub: s.id } as never}
                                onClick={() => {
                                  pendingSubRef.current = { topicId: t.id, subId: s.id };
                                }}
                                className="flex items-center rounded-r-[3px] rounded-l-none border-l-2 border-transparent px-2.5 py-1.5 text-[12.5px] leading-snug text-muted transition-colors hover:bg-raised/50 hover:text-fg"
                              >
                                <span className="truncate">{s.title}</span>
                              </Link>
                            );
                          })}
                        </div>
                      ) : null}
                    </div>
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
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5 text-xs font-medium text-muted">
                <span>{current.title}</span>
                {activeSubdoc ? (
                  <>
                    <span className="text-faint">›</span>
                    <span className="text-fg">{activeSubdoc.title}</span>
                  </>
                ) : null}
              </div>
              <h2 className="mt-0.5 text-lg font-semibold tracking-[-0.02em]">{activeSubdoc?.title ?? current.title}</h2>
              <p className="mt-0.5 text-[13px] text-muted">{activeSubdoc?.summary ?? current.summary}</p>
            </div>
            <Badge tone="neutral" className="font-mono">
              /docs/{current.id}
              {activeSubId ? `?sub=${activeSubId}` : ""}
            </Badge>
          </div>

          <div className="space-y-4">{activeSubdoc ? activeSubdoc.render() : null}</div>

          <div className="flex flex-col gap-2 border-t border-line pt-4 sm:flex-row sm:items-center sm:justify-between">
            {prevEntry ? (
              prevEntry.topic.id === current.id ? (
                <button
                  type="button"
                  onClick={() => selectSubdoc(prevEntry.subdoc.id)}
                  className={cn(buttonClass("ghost", "sm"), "max-w-full min-w-0 justify-start self-start")}
                >
                  <ArrowLeft className="shrink-0" />
                  <span className="truncate">{prevEntry.subdoc.title}</span>
                </button>
              ) : (
                <Link
                  to="/docs/$topic"
                  params={{ topic: prevEntry.topic.id }}
                  search={{ sub: prevEntry.subdoc.id } as never}
                  onClick={() => {
                    pendingSubRef.current = { topicId: prevEntry.topic.id, subId: prevEntry.subdoc.id };
                  }}
                  className={cn(buttonClass("ghost", "sm"), "max-w-full min-w-0 justify-start self-start")}
                >
                  <ArrowLeft className="shrink-0" />
                  <span className="truncate">
                    {prevEntry.topic.title}: {prevEntry.subdoc.title}
                  </span>
                </Link>
              )
            ) : (
              <span className="hidden sm:inline" />
            )}
            {nextEntry ? (
              nextEntry.topic.id === current.id ? (
                <button
                  type="button"
                  onClick={() => selectSubdoc(nextEntry.subdoc.id)}
                  className={cn(buttonClass("ghost", "sm"), "max-w-full min-w-0 justify-end self-end")}
                >
                  <span className="truncate">{nextEntry.subdoc.title}</span>
                  <ArrowRight className="shrink-0" />
                </button>
              ) : (
                <Link
                  to="/docs/$topic"
                  params={{ topic: nextEntry.topic.id }}
                  search={{ sub: nextEntry.subdoc.id } as never}
                  onClick={() => {
                    pendingSubRef.current = { topicId: nextEntry.topic.id, subId: nextEntry.subdoc.id };
                  }}
                  className={cn(buttonClass("ghost", "sm"), "max-w-full min-w-0 justify-end self-end")}
                >
                  <span className="truncate">
                    {nextEntry.topic.title}: {nextEntry.subdoc.title}
                  </span>
                  <ArrowRight className="shrink-0" />
                </Link>
              )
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
