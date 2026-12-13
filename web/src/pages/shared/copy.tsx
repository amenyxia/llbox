import { useState } from "react";
import { Check, Copy } from "lucide-react";
import { toast } from "sonner";
import { copyText } from "@/lib/utils";
import { Button } from "@/components/ui/button";

/** A button that copies `text` and briefly confirms. */
export function CopyButton({ text, label = "Copy", size = "sm" }: { text: string; label?: string; size?: "sm" | "md" }) {
  const [done, setDone] = useState(false);
  return (
    <Button
      size={size}
      variant="outline"
      onClick={async () => {
        if (await copyText(text)) {
          setDone(true);
          setTimeout(() => setDone(false), 1800);
        } else toast.error("Couldn't copy. Select the text and copy it by hand.");
      }}
    >
      {done ? <Check /> : <Copy />} {done ? "Copied" : label}
    </Button>
  );
}

/** A read-only, selectable box for a long code or link, with a copy button. */
export function CopyBox({ value, label, mono = true }: { value: string; label: string; mono?: boolean }) {
  return (
    <div className="space-y-2">
      <textarea
        readOnly
        aria-label={label}
        value={value}
        rows={Math.min(5, Math.max(2, Math.ceil(value.length / 48)))}
        onFocus={(e) => e.currentTarget.select()}
        className={`w-full resize-none rounded-[3px] border border-line bg-raised p-2.5 text-[12.5px] leading-relaxed break-all focus:border-accent focus:outline-none ${mono ? "font-mono" : ""}`}
      />
      <CopyButton text={value} />
    </div>
  );
}

/** Notes about what was removed or changed when sharing or importing. */
export function Notes({ notes, title = "Left out for safety" }: { notes: string[]; title?: string }) {
  if (!notes.length) return null;
  return (
    <div className="space-y-1.5 rounded-[3px] border border-line bg-raised/50 p-3 text-[13px]">
      <p className="font-medium">{title}</p>
      <ul className="list-disc space-y-1 pl-5 text-muted">
        {notes.map((n, i) => (
          <li key={i} className="break-words">{n}</li>
        ))}
      </ul>
    </div>
  );
}

export function downloadText(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: "text/yaml" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}
