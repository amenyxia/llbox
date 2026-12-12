import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { FlaskConical } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useModels } from "@/lib/queries";
import type { Plan } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { CheckedEditor } from "@/components/checked-editor";
import { Skeleton } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";

const EXAMPLES: { title: string; text: string; yaml: string }[] = [
  {
    title: "Take turns (swap)",
    text: "Only one of these models is loaded at a time; loading one unloads the other.",
    yaml: `groups:
  chat-models:
    mode: swap
    members: ["qwen*", "llama*"]
`,
  },
  {
    title: "Keep memory free",
    text: "Always leave some memory spare so the computer stays responsive.",
    yaml: `reserve:
  gpu0: 1GiB
  ram: 4GiB
`,
  },
  {
    title: "Favourite model stays",
    text: "Higher priority models are the last to be unloaded.",
    yaml: `priority:
  "my-main-model": 10
`,
  },
  {
    title: "Unload when idle",
    text: "Free memory after a model sits unused for a while.",
    yaml: `rules:
  - idle:
      after: 30m
`,
  },
  {
    title: "At most two loaded",
    text: "Never keep more than two models in memory at once.",
    yaml: `rules:
  - max_loaded: 2
`,
  },
];

function Guide() {
  return (
    <Card>
      <CardHeader title="How scheduling works" description="Your memory is limited, so llbox decides what stays loaded. The defaults are fine for most people." />
      <CardBody className="space-y-4 text-[13px] leading-relaxed">
        <div>
          <div className="mb-1 font-medium">Groups</div>
          <ul className="space-y-1 text-muted">
            <li><strong className="text-fg">swap</strong> — one at a time; the newest replaces the others.</li>
            <li><strong className="text-fg">exclusive</strong> — like swap, but nothing outside the group may run beside them.</li>
            <li><strong className="text-fg">persistent</strong> — loaded once and never evicted automatically.</li>
            <li><strong className="text-fg">shared</strong> — may live side by side as long as they fit.</li>
          </ul>
        </div>
        <div className="space-y-1 text-muted">
          <p><strong className="text-fg">priority</strong> — a number per model; higher stays longer when memory runs short.</p>
          <p><strong className="text-fg">claims</strong> — how much memory a model needs, if llbox's estimate is off (e.g. <code className="font-mono">gpu0: 20GiB</code>).</p>
          <p><strong className="text-fg">prefer</strong> — when making room, <em>free</em> (keep the program, release memory — quick to resume) or <em>stop</em> (shut it down).</p>
          <p><strong className="text-fg">reserve</strong> — memory kept free on purpose.</p>
          <p><strong className="text-fg">rules</strong> — <em>evict</em> (unload X when Y loads), <em>idle</em> (unload after unused for a time), <em>max_loaded</em> (a cap on how many).</p>
        </div>
      </CardBody>
    </Card>
  );
}

function DryRun() {
  const models = useModels();
  const [id, setId] = useState("");
  const m = useMutation({ mutationFn: () => api.post<Plan>("/scheduler/plan", { model_id: id }), onError: (e) => toast.error(errorMessage(e)) });
  const plan = m.data;
  return (
    <Card>
      <CardHeader icon={<FlaskConical />} title="Try it first" description="Pick a model to see what llbox would unload to load it. Nothing actually happens." />
      <CardBody className="space-y-3">
        <div className="flex flex-wrap gap-2">
          <div className="min-w-56 flex-1">
            <Select aria-label="Model to try" value={id} onChange={setId} placeholder="Choose a model…" options={(models.data ?? []).map((x) => ({ value: x.id, label: x.name || x.id }))} />
          </div>
          <Button variant="outline" disabled={!id} loading={m.isPending} onClick={() => m.mutate()}>
            Explain
          </Button>
        </div>
        {plan ? (
          <div className="space-y-2 rounded-[3px] bg-raised p-3 text-[13px] leading-relaxed">
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={plan.already_loaded ? "accent" : plan.fits ? "ok" : "bad"}>{plan.already_loaded ? "Already loaded" : plan.fits ? "Fits" : "Won't fit"}</Badge>
              {plan.evict.length ? <Badge tone="warn">Unloads {plan.evict.length}</Badge> : null}
            </div>
            <p>{plan.summary}</p>
            {plan.evict.length ? (
              <ul className="list-disc pl-5 text-muted">
                {plan.evict.map((e) => (
                  <li key={e.id}>
                    {e.id} ({e.via === "free" ? "memory released" : "stopped"}) — {e.reason}
                  </li>
                ))}
              </ul>
            ) : null}
            {plan.notes?.length ? <ul className="list-disc pl-5 text-muted">{plan.notes.map((n) => <li key={n}>{n}</li>)}</ul> : null}
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}

export function SchedulingPanel() {
  const can = useCan("settings.manage");
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["scheduler", "policy"], queryFn: () => api.get<{ yaml: string }>("/scheduler/policy") });
  const [text, setText] = useState("");
  const [baseYaml, setBaseYaml] = useState<string | null>(null);
  const [err, setErr] = useState("");
  const [broken, setBroken] = useState(false);
  useEffect(() => {
    if (!q.data) return;
    // Only adopt refreshed server YAML when the user has no unsaved local edits.
    if (baseYaml === null || text === baseYaml) {
      setText(q.data.yaml);
      setBaseYaml(q.data.yaml);
    }
  }, [q.data, baseYaml, text]);
  const save = useMutation({
    mutationFn: () => api.put("/scheduler/policy", { yaml: text }),
    onSuccess: () => {
      setErr("");
      setBaseYaml(text);
      toast.success("Scheduling saved");
      qc.invalidateQueries({ queryKey: ["scheduler"] });
    },
    onError: (e) => setErr(errorMessage(e)),
  });
  const dirty = q.data != null && text !== q.data.yaml;
  const insert = (y: string) => setText((t) => (t.trim() && t.trim() !== "{}" ? t.replace(/\s*$/, "\n") + y : y));

  return (
    <div className="grid items-start gap-4 lg:grid-cols-[1.3fr_1fr]">
      <div className="space-y-4">
        <Card>
          <CardHeader title="Scheduling policy" description="Written as simple YAML. Leave it empty to use the defaults." />
          <CardBody className="space-y-3">
            {q.isLoading ? (
              <Skeleton className="h-60" />
            ) : (
              <CheckedEditor kind="policy" value={text} onChange={setText} readOnly={!can} minHeight={280} onChecked={setBroken} />
            )}
            {err ? <pre className="rounded-lg bg-bad-soft p-2.5 font-mono text-[12px] whitespace-pre-wrap text-bad">{err}</pre> : null}
            {q.error ? <p className="text-[13px] text-bad">{errorMessage(q.error)}</p> : null}
            {can ? (
              <div className="flex gap-2">
                <Button variant="primary" loading={save.isPending} disabled={!dirty || broken} onClick={() => save.mutate()}>
                  Save policy
                </Button>
                <Button variant="ghost" disabled={!dirty} onClick={() => { setText(q.data?.yaml ?? ""); setErr(""); }}>
                  Discard changes
                </Button>
              </div>
            ) : (
              <p className="text-xs text-muted">Only people who can change settings can edit the policy.</p>
            )}
          </CardBody>
        </Card>
        <DryRun />
      </div>
      <div className="space-y-4">
        <Guide />
        {can ? (
          <Card>
            <CardHeader title="Examples" description="Adds the snippet to the end of the editor. Review, then save." />
            <CardBody className="space-y-2">
              {EXAMPLES.map((e) => (
                <button key={e.title} onClick={() => insert(e.yaml)} className="w-full rounded-[3px] border border-line p-3 text-left hover:bg-raised">
                  <div className="text-[13px] font-medium">{e.title}</div>
                  <div className="text-xs text-muted">{e.text}</div>
                </button>
              ))}
            </CardBody>
          </Card>
        ) : null}
      </div>
    </div>
  );
}
