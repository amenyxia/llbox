import { useState } from "react";
import { ChevronDown } from "lucide-react";
import { useCan } from "@/lib/auth";
import { busyRate, money, usePricing } from "@/lib/costs";
import { useFeature } from "@/lib/features";
import { cn } from "@/lib/utils";
import { HourlyCostEditor } from "./hourly-cost";

/** A computer's hourly cost, on its card in Network. Shown when the cost feature is on. */
export function ComputerCostRow({ id, name }: { id: string; name: string }) {
  const on = useFeature("costs");
  const can = useCan("settings.manage");
  const canModels = useCan("models.read");
  const pricing = usePricing(on && canModels);
  const [open, setOpen] = useState(false);
  if (!on || !pricing.data) return null;
  const h = pricing.data.computers[id]?.hourly;
  const rate = busyRate(h);
  return (
    <div className="mt-3 border-t border-line pt-3 text-[13px]">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full flex-wrap items-center gap-2 text-left">
        <ChevronDown className={cn("size-4 shrink-0 text-muted transition-transform", !open && "-rotate-90")} />
        <span className="font-medium">Hourly cost</span>
        <span className="text-muted">{rate > 0 ? `≈ ${money(rate, pricing.data.currency)} per hour of work` : "not set"}</span>
      </button>
      {open ? (
        <div className="mt-3">
          <HourlyCostEditor computer={id} name={name} current={h} currency={pricing.data.currency} canEdit={can} compact />
        </div>
      ) : null}
    </div>
  );
}
