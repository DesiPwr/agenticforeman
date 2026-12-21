import { useState } from "react";

export interface Point {
  at: string;
  value: number;
}

const width = 240;
const height = 64;
const pad = 4;

// Sparkline is one figure over time: a single 2px line in one hue on a
// recessive baseline, its latest value labelled, and a hover tooltip on
// each reading. One figure per chart, so two scales never share an axis.
export function Sparkline({ label, title, unit, points }: { label: string; title: string; unit: string; points: Point[] }) {
  const [hover, setHover] = useState<number>();
  const fmt = (v: number) => `${v.toFixed(1)}${unit === "%" ? "%" : unit ? ` ${unit}` : ""}`;
  const last = points.at(-1);
  const times = points.map((p) => new Date(p.at).getTime());
  const values = points.map((p) => p.value);
  const t0 = Math.min(...times);
  const t1 = Math.max(...times);
  const top = Math.max(...values, 0) || 1;
  const x = (t: number) => pad + (t1 === t0 ? (width - 2 * pad) / 2 : ((t - t0) / (t1 - t0)) * (width - 2 * pad));
  const y = (v: number) => height - pad - (v / top) * (height - 2 * pad);
  const xy = points.map((p, i) => [x(times[i] ?? 0), y(p.value)] as const);
  const shown = hover === undefined ? undefined : points[hover];
  return (
    <figure className="m-0">
      <figcaption className="flex justify-between text-xs">
        <span>{title}</span>
        <span>{shown ? `${fmt(shown.value)} at ${new Date(shown.at).toLocaleTimeString()}` : last ? `now ${fmt(last.value)}` : "no readings"}</span>
      </figcaption>
      <svg
        role="img"
        aria-label={`${label}: ${points.length} readings${last ? `, latest ${fmt(last.value)}` : ""}`}
        viewBox={`0 0 ${width} ${height}`}
        className="h-16 w-full"
        onMouseLeave={() => setHover(undefined)}
      >
        <line x1={pad} x2={width - pad} y1={height - pad} y2={height - pad} stroke="#E5E7EB" strokeWidth={1} />
        {xy.length > 1 && (
          <polyline
            points={xy.map(([px, py]) => `${px},${py}`).join(" ")}
            fill="none"
            stroke="#2563EB"
            strokeWidth={2}
            strokeLinejoin="round"
            strokeLinecap="round"
          />
        )}
        {xy.map(([px, py], i) => (
          // A hit target wider than the mark, for the tooltip.
          <g key={points[i]?.at ?? i} onMouseEnter={() => setHover(i)}>
            <rect x={px - 6} y={0} width={12} height={height} fill="transparent" />
            {(hover === i || i === xy.length - 1) && <circle cx={px} cy={py} r={4} fill="#2563EB" stroke="#FFFFFF" strokeWidth={2} />}
          </g>
        ))}
      </svg>
    </figure>
  );
}
