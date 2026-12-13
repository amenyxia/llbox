import { ArrowLeft, Server } from "lucide-react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useManaged } from "@/lib/managed";
import { Button } from "@/components/ui/button";

/** Shown when another computer is selected: what you're editing and the way back. */
export function ManagingBanner() {
  const m = useManaged();
  const navigate = useNavigate();
  if (!m.remote) return null;
  return (
    <div
      role="status"
      className="mb-5 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-[3px] border border-accent/30 bg-accent-soft px-4 py-2.5 text-[13.5px]"
    >
      <Server className="size-4 shrink-0 text-accent" />
      <span className="min-w-48 flex-1">
        You're managing <strong className="font-semibold">{m.known ? m.name : "another computer"}</strong>
        {m.computer?.role === "worker" ? " (worker)" : ""}. Everything you change here happens on that computer.
      </span>
      <Button size="sm" variant="outline" onClick={() => navigate({ to: ".", search: (p: { on?: string }) => ({ ...p, on: undefined }) })}>
        <ArrowLeft /> Back to this computer
      </Button>
    </div>
  );
}

/** A small note for pages whose settings are shared by every computer. */
export function SharedNote() {
  const m = useManaged();
  if (!m.remote) return null;
  return (
    <p className="mb-4 rounded-[3px] border border-line bg-raised px-3 py-2 text-[13px] text-muted">
      These are shared by all your computers. You're looking at them from this one, not from {m.name}.{" "}
      <Link to="." search={(p: { on?: string }) => ({ ...p, on: undefined })} className="text-accent hover:underline">
        Back to this computer
      </Link>
    </p>
  );
}
