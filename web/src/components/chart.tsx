import { useEffect, useRef, useState } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";

/**
 * A small uPlot line chart. x is unix seconds; each series is one line.
 * Colors come from the design tokens and update live when light/dark changes.
 */
export function LineChart({
  x,
  series,
  height = 160,
  yLabel,
}: {
  x: number[];
  series: { label: string; values: (number | null)[]; color?: string }[];
  height?: number;
  yLabel?: string;
}) {
  const host = useRef<HTMLDivElement>(null);
  const [themeRev, setThemeRev] = useState(0);

  useEffect(() => {
    const mo = new MutationObserver(() => setThemeRev((n) => n + 1));
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => mo.disconnect();
  }, []);

  useEffect(() => {
    const el = host.current!;
    const css = getComputedStyle(document.documentElement);
    const tok = (n: string) => css.getPropertyValue(n).trim();
    const palette = [tok("--color-accent"), tok("--color-ok"), tok("--color-warn"), tok("--color-bad")];
    const axis = { stroke: tok("--color-muted"), grid: { stroke: tok("--color-line"), width: 1 }, ticks: { stroke: tok("--color-line") } };
    const plot = new uPlot(
      {
        width: el.clientWidth || 400,
        height,
        legend: { show: series.length > 1 },
        cursor: { drag: { x: false, y: false } },
        scales: { x: { time: true } },
        axes: [axis, { ...axis, label: yLabel, size: 50 }],
        series: [{}, ...series.map((s, i) => ({ label: s.label, stroke: s.color ?? palette[i % palette.length], width: 2, points: { show: false } }))],
      },
      [x, ...series.map((s) => s.values)] as uPlot.AlignedData,
      el,
    );
    const ro = new ResizeObserver(() => {
      if (el.clientWidth > 0) plot.setSize({ width: el.clientWidth, height });
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
      plot.destroy();
    };
  }, [x, series, height, yLabel, themeRev]);
  return <div ref={host} className="w-full min-w-0 overflow-hidden [&_.u-legend]:text-xs [&_.u-legend]:text-muted" />;
}
