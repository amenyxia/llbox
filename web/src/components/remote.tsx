import { Link } from "@tanstack/react-router";
import { useManaged } from "@/lib/managed";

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
