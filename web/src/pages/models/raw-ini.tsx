import { Suspense, lazy, useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, FileCode2, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useInstalls } from "@/lib/queries";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, Skeleton } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";

const LazyCheckedEditor = lazy(() => import("@/components/checked-editor").then((m) => ({ default: m.CheckedEditor })));

type ImportResult = {
  created: string[];
  updated: string[];
  warnings: string[];
  needs_download?: string[];
};

export function RawIniEditor() {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");
  const installs = useInstalls();
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);

  const [installId, setInstallId] = useState("");
  const effectiveInstall = installId && runners.some((r) => r.id === installId) ? installId : (runners[0]?.id ?? "");

  const iniQuery = useQuery({
    queryKey: ["models", "raw-ini", effectiveInstall],
    enabled: !!effectiveInstall,
    queryFn: () => api.text(`/installs/${seg(effectiveInstall)}/models.ini`),
  });

  const [text, setText] = useState("");
  const [loadedText, setLoadedText] = useState("");
  const [broken, setBroken] = useState(false);
  const [replace, setReplace] = useState(true);
  const [copied, setCopied] = useState(false);
  const [result, setResult] = useState<ImportResult | null>(null);

  useEffect(() => {
    if (iniQuery.data !== undefined) {
      setText(iniQuery.data);
      setLoadedText(iniQuery.data);
    }
  }, [effectiveInstall, iniQuery.data, iniQuery.dataUpdatedAt]);

  const apply = useMutation({
    mutationFn: () => api.post<ImportResult>(`/installs/${seg(effectiveInstall)}/models.ini`, { ini: text, replace }),
    onSuccess: (r) => {
      setResult(r);
      qc.invalidateQueries({ queryKey: ["models"] });
      qc.invalidateQueries({ queryKey: ["param-layers"] });
      void iniQuery.refetch();
      toast.success(`Applied models.ini: ${r.created.length} added, ${r.updated.length} updated`);
    },
    onError: (e) => toast.error("Failed to apply models.ini", { description: errorMessage(e) }),
  });

  const copyIni = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("Couldn't copy to clipboard");
    }
  };

  if (installs.isLoading) {
    return <Skeleton className="h-96" />;
  }

  if (runners.length === 0) {
    return (
      <Empty icon={<FileCode2 />} title="No runner engines installed">
        Install an engine first to view and edit its live models.ini configuration.
      </Empty>
    );
  }

  const dirty = text !== loadedText;

  return (
    <div className="space-y-4">
      <Card variant="panel" className="overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line bg-raised/45 px-4 py-3">
          <div className="flex flex-wrap items-center gap-3">
            <div className="w-56">
              <Select
                aria-label="Engine"
                value={effectiveInstall}
                onChange={(v) => {
                  setInstallId(v);
                  setResult(null);
                }}
                options={runners.map((r) => ({ value: r.id, label: r.name }))}
              />
            </div>
            {dirty ? <Badge tone="warn">unsaved edits</Badge> : null}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="outline"
              loading={iniQuery.isFetching}
              onClick={() => {
                setResult(null);
                void iniQuery.refetch();
              }}
            >
              <RefreshCw /> Refresh
            </Button>
            <Button size="sm" variant="outline" disabled={!text} onClick={copyIni}>
              {copied ? <Check className="text-ok" /> : <Copy />}
              {copied ? "Copied" : "Copy"}
            </Button>
          </div>
        </div>

        <div className="space-y-3 p-4">
          <p className="text-xs leading-relaxed text-muted">
            Live <code className="text-fg">models.ini</code> for this engine. Supports engine defaults <code className="text-fg">[*]</code>, family layers{" "}
            <code className="text-fg">[family.&lt;name&gt;]</code>, tag layers <code className="text-fg">[tag.&lt;name&gt;]</code>, and model sections{" "}
            <code className="text-fg">[&lt;model-id&gt;]</code>.
          </p>

          {iniQuery.isLoading ? (
            <Skeleton className="h-80" />
          ) : iniQuery.isError ? (
            <div className="rounded-[3px] border border-line bg-bad-soft px-3 py-2.5 text-[13px] text-bad">
              Couldn&rsquo;t load models.ini: {errorMessage(iniQuery.error)}
            </div>
          ) : (
            <Suspense fallback={<Skeleton className="h-80" />}>
              <LazyCheckedEditor
                kind="ini"
                language="text"
                value={text}
                onChange={setText}
                onChecked={setBroken}
                readOnly={!canEdit}
                minHeight={360}
                okMessage="Valid models.ini syntax"
              />
            </Suspense>
          )}
        </div>

        {canEdit ? (
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line bg-raised/35 px-4 py-3">
            <label className="flex cursor-pointer items-start gap-2.5 text-[13px]">
              <input
                type="checkbox"
                checked={replace}
                onChange={(e) => setReplace(e.target.checked)}
                className="mt-0.5 size-4 rounded-[2px] border border-line accent-accent"
              />
              <span>
                <span className="font-medium">Replace existing models</span>
                <span className="block text-xs text-muted">
                  {replace
                    ? "Overwrites matching models and replaces parameter layers wholesale."
                    : "Only adds new models and keeps existing model and layer values."}
                </span>
              </span>
            </label>

            <div className="flex items-center gap-2">
              <Button
                size="sm"
                variant="ghost"
                disabled={!dirty || apply.isPending}
                onClick={() => setText(loadedText)}
              >
                Reset
              </Button>
              <Button
                variant="primary"
                loading={apply.isPending}
                disabled={broken || !effectiveInstall || !text.trim()}
                onClick={() => apply.mutate()}
              >
                Apply .ini
              </Button>
            </div>
          </div>
        ) : null}
      </Card>

      {result ? (
        <Card variant="panel" className="space-y-2 p-4 text-[13px]">
          <div className="flex flex-wrap items-center gap-2">
            <Badge tone="ok">{result.created.length} added</Badge>
            <Badge tone="accent">{result.updated.length} updated</Badge>
            {result.warnings.length > 0 ? <Badge tone="warn">{result.warnings.length} warnings</Badge> : null}
          </div>
          {result.created.length > 0 ? <p className="text-muted">Added: {result.created.join(", ")}</p> : null}
          {result.updated.length > 0 ? <p className="text-muted">Updated: {result.updated.join(", ")}</p> : null}
          {result.needs_download && result.needs_download.length > 0 ? (
            <p className="text-muted">Needs download: {result.needs_download.join(", ")}</p>
          ) : null}
          {result.warnings.map((w, i) => (
            <p key={i} className="text-warn">
              {w}
            </p>
          ))}
        </Card>
      ) : null}
    </div>
  );
}
