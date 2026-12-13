import { Suspense, lazy, useEffect, useMemo, useState, type ReactNode } from "react";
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
import type { ActivateIniResult, LibraryIni } from "./library";

const LazyCheckedEditor = lazy(() => import("@/components/checked-editor").then((m) => ({ default: m.CheckedEditor })));

type ImportResult = {
  created: string[];
  updated: string[];
  warnings: string[];
  needs_download?: string[];
};

export function RawIniEditor({
  presetName,
  activeInstallIds = [],
}: {
  presetName?: string | null;
  activeInstallIds?: string[];
}) {
  if (presetName) {
    return <PresetIniEditor key={presetName} presetName={presetName} activeInstallIds={activeInstallIds} />;
  }
  return <LiveIniEditor />;
}

function PresetIniEditor({
  presetName,
  activeInstallIds,
}: {
  presetName: string;
  activeInstallIds: string[];
}) {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");

  const presetQuery = useQuery({
    queryKey: ["library", "ini", presetName],
    enabled: !!presetName,
    queryFn: () => api.get<LibraryIni>(`/library/ini/${seg(presetName)}`),
    staleTime: 0,
  });

  const [text, setText] = useState("");
  const [loadedText, setLoadedText] = useState("");
  const [broken, setBroken] = useState(false);

  useEffect(() => {
    if (presetQuery.data !== undefined) {
      const content = presetQuery.data.text ?? "";
      setText(content);
      setLoadedText(content);
    }
  }, [presetName, presetQuery.data, presetQuery.dataUpdatedAt]);

  const save = useMutation({
    mutationFn: () => api.put(`/library/ini/${seg(presetName)}`, { text }),
    onSuccess: () => {
      setLoadedText(text);
      void qc.invalidateQueries({ queryKey: ["library"] });
      toast.success(`Saved preset "${presetName}"`);
    },
    onError: (e) => toast.error("Failed to save preset", { description: errorMessage(e) }),
  });

  const saveAndApply = useMutation({
    mutationFn: async () => {
      await api.put(`/library/ini/${seg(presetName)}`, { text });
      const reports: ActivateIniResult[] = [];
      for (const installId of activeInstallIds) {
        reports.push(
          await api.post<ActivateIniResult>(`/library/ini/${seg(presetName)}/activate`, {
            install_id: installId,
            replace: true,
          }),
        );
      }
      return reports;
    },
    onSuccess: () => {
      setLoadedText(text);
      void qc.invalidateQueries({ queryKey: ["models"] });
      void qc.invalidateQueries({ queryKey: ["param-layers"] });
      void qc.invalidateQueries({ queryKey: ["library"] });
      toast.success(`Saved & applied "${presetName}"`, {
        description: `Synced with ${activeInstallIds.length} active engine${activeInstallIds.length === 1 ? "" : "s"}.`,
      });
    },
    onError: (e) => toast.error("Failed to save & apply preset", { description: errorMessage(e) }),
  });

  const dirty = text !== loadedText;
  const isActive = activeInstallIds.length > 0;
  const busy = save.isPending || saveAndApply.isPending;
  const unavailable = presetQuery.isLoading || presetQuery.isError;

  return (
    <IniEditorShell
      headerLeft={
        <>
          <span className="text-[13px] font-semibold">{presetName}</span>
          {isActive ? (
            <Badge tone="ok">
              <Check /> Active
            </Badge>
          ) : null}
          {dirty ? <Badge tone="warn">unsaved edits</Badge> : null}
        </>
      }
      onRefresh={() => void presetQuery.refetch()}
      isFetching={presetQuery.isFetching}
      isLoading={presetQuery.isLoading}
      isError={presetQuery.isError}
      error={presetQuery.error}
      errorLabel={`preset "${presetName}"`}
      description={
        <>
          Shared library preset <code className="text-fg">{presetName}</code>.{" "}
          {isActive
            ? "Currently active — use Save & Apply to keep the live engine in sync."
            : "Saved in the shared library across your computers."}
        </>
      }
      text={text}
      onChange={setText}
      onChecked={setBroken}
      readOnly={!canEdit}
      footer={
        canEdit ? (
          <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line bg-raised/35 px-4 py-3">
            {dirty ? (
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => setText(loadedText)}>
                Discard
              </Button>
            ) : null}
            <Button
              variant={isActive ? "outline" : "primary"}
              loading={save.isPending}
              disabled={unavailable || broken || !dirty || !text.trim() || saveAndApply.isPending}
              onClick={() => save.mutate()}
            >
              Save preset
            </Button>
            {isActive ? (
              <Button
                variant="primary"
                loading={saveAndApply.isPending}
                disabled={unavailable || broken || !text.trim() || save.isPending}
                onClick={() => saveAndApply.mutate()}
              >
                Save &amp; Apply
              </Button>
            ) : null}
          </div>
        ) : null
      }
    />
  );
}

function LiveIniEditor() {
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
      <IniEditorShell
        headerLeft={
          <>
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
          </>
        }
        onRefresh={() => {
          setResult(null);
          void iniQuery.refetch();
        }}
        isFetching={iniQuery.isFetching}
        isLoading={iniQuery.isLoading}
        isError={iniQuery.isError}
        error={iniQuery.error}
        errorLabel="models.ini"
        description={
          <>
            Live <code className="text-fg">models.ini</code> for this engine. Supports engine defaults <code className="text-fg">[*]</code>, family layers{" "}
            <code className="text-fg">[family.&lt;name&gt;]</code>, tag layers <code className="text-fg">[tag.&lt;name&gt;]</code>, and model sections{" "}
            <code className="text-fg">[&lt;model-id&gt;]</code>.
          </>
        }
        text={text}
        onChange={setText}
        onChecked={setBroken}
        readOnly={!canEdit}
        footer={
          canEdit ? (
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
          ) : null
        }
      />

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

function IniEditorShell({
  headerLeft,
  onRefresh,
  isFetching,
  isLoading,
  isError,
  error,
  errorLabel,
  description,
  text,
  onChange,
  onChecked,
  readOnly,
  footer,
}: {
  headerLeft: ReactNode;
  onRefresh: () => void;
  isFetching: boolean;
  isLoading: boolean;
  isError: boolean;
  error: unknown;
  errorLabel: string;
  description: ReactNode;
  text: string;
  onChange: (value: string) => void;
  onChecked: (broken: boolean) => void;
  readOnly: boolean;
  footer?: ReactNode;
}) {
  const [copied, setCopied] = useState(false);

  const copyIni = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("Couldn't copy to clipboard");
    }
  };

  return (
    <Card variant="panel" className="overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line bg-raised/45 px-4 py-3">
        <div className="flex flex-wrap items-center gap-3">{headerLeft}</div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" loading={isFetching} onClick={onRefresh}>
            <RefreshCw /> Refresh
          </Button>
          <Button size="sm" variant="outline" disabled={!text} onClick={copyIni}>
            {copied ? <Check className="text-ok" /> : <Copy />}
            {copied ? "Copied" : "Copy"}
          </Button>
        </div>
      </div>

      <div className="space-y-3 p-4">
        <p className="text-xs leading-relaxed text-muted">{description}</p>

        {isLoading ? (
          <Skeleton className="h-80" />
        ) : isError ? (
          <div className="rounded-[3px] border border-line bg-bad-soft px-3 py-2.5 text-[13px] text-bad">
            Couldn&rsquo;t load {errorLabel}: {errorMessage(error)}
          </div>
        ) : (
          <Suspense fallback={<Skeleton className="h-80" />}>
            <LazyCheckedEditor
              kind="ini"
              language="text"
              value={text}
              onChange={onChange}
              onChecked={onChecked}
              readOnly={readOnly}
              minHeight={360}
              okMessage="Valid models.ini syntax"
            />
          </Suspense>
        )}
      </div>

      {footer}
    </Card>
  );
}
