import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, errorMessage, setCsrf } from "@/lib/api";
import type { Me } from "@/lib/types";
import { BrandMark } from "@/components/brand-mark";
import { Button } from "@/components/ui/button";
import { Field, Input } from "@/components/ui/input";
import { FeaturesChoiceField, type FeaturesChoice } from "@/components/features-choice";

function Frame({ title, subtitle, children }: { title: string; subtitle: ReactNode; children: ReactNode }) {
  return (
    <div className="grid min-h-dvh place-items-center px-4 py-10">
      <div className="w-full max-w-sm animate-in">
        <div className="mb-7 flex flex-col items-center text-center">
          <div className="mb-3.5 grid size-11 place-items-center rounded-xl bg-accent text-accent-fg shadow-card">
            <BrandMark className="size-5" />
          </div>
          <h1 className="text-[21px] font-semibold tracking-[-0.025em]">{title}</h1>
          <p className="mt-1.5 text-[13px] leading-relaxed text-muted">{subtitle}</p>
        </div>
        <div className="rounded-(--radius-card) border border-line bg-surface p-6">{children}</div>
      </div>
    </div>
  );
}

function useSignedIn() {
  const qc = useQueryClient();
  return (me: Me) => {
    setCsrf(me.csrf);
    qc.setQueryData(["auth"], { me });
  };
}

export function LoginPage() {
  const done = useSignedIn();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      done(await api.post<Me>("/auth/login", { username, password }));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Frame title="Sign in to llbox" subtitle="Local inference engines and gateway control.">
      <form onSubmit={submit} className="space-y-4">
        <Field label="Username" htmlFor="u">
          <Input id="u" autoComplete="username" autoFocus value={username} onChange={(e) => setUsername(e.target.value)} required />
        </Field>
        <Field label="Password" htmlFor="p">
          <Input id="p" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </Field>
        {error ? <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{error}</p> : null}
        <Button variant="primary" type="submit" className="w-full" loading={busy}>
          Sign in
        </Button>
      </form>
      <p className="mt-5 text-center text-xs leading-relaxed text-muted">
        Forgot it? On this machine, run <code className="rounded bg-raised px-1">llbox reset-password &lt;username&gt;</code>.
      </p>
    </Frame>
  );
}

export function SetupPage() {
  const done = useSignedIn();
  const [code, setCode] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  // `llbox init` may have chosen Advanced: pre-select it unless the user already clicked.
  const [choice, setChoice] = useState<FeaturesChoice>("basic");
  const touched = useRef(false);
  useEffect(() => {
    api
      .get<{ features?: string }>("/setup")
      .then((s) => {
        if (!touched.current && s.features === "advanced") setChoice("advanced");
      })
      .catch(() => undefined);
  }, []);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (password !== confirm) {
      setError("The passwords don't match.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      done(await api.post<Me>("/setup", { code: code.trim(), username, password, features: choice }));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Frame
      title="Set up llbox"
      subtitle={
        <>
          Create the owner account using the setup code printed at startup, or run{" "}
          <code className="rounded bg-raised px-1">llbox setup-code</code> on this machine.
        </>
      }
    >
      <form onSubmit={submit} className="space-y-4">
        <Field label="Setup code" htmlFor="c">
          <Input id="c" autoComplete="off" autoFocus placeholder="XXXX-XXXX-XXXX-XXXX" className="font-mono tracking-wider uppercase" value={code} onChange={(e) => setCode(e.target.value)} required />
        </Field>
        <Field label="Username" htmlFor="u">
          <Input id="u" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
        </Field>
        <Field label="Password" htmlFor="p" help="At least 10 characters. A few random words work well.">
          <Input id="p" type="password" autoComplete="new-password" minLength={10} value={password} onChange={(e) => setPassword(e.target.value)} required />
        </Field>
        <Field label="Confirm password" htmlFor="p2">
          <Input id="p2" type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} required />
        </Field>
        <FeaturesChoiceField
          value={choice}
          onChange={(v) => {
            touched.current = true;
            setChoice(v);
          }}
        />
        {error ? <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{error}</p> : null}
        <Button variant="primary" type="submit" className="w-full" loading={busy}>
          Create owner account
        </Button>
      </form>
    </Frame>
  );
}
