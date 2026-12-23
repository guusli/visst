import { area, line } from "d3-shape";
import { useState } from "react";
import { formatDate, formatMoney } from "./format";
import { useWidth } from "./ui";

type Point = { date: string; balance: number };

const HEIGHT = 200;
const MARGIN = 8;

export function BalanceChart({ balances, currency }: { balances: Point[]; currency: string }) {
  const [container, width] = useWidth<HTMLElement>();
  const [activeIndex, setActiveIndex] = useState<number>();

  const first = balances[0];
  const last = balances.at(-1);
  if (!first || !last) return null;

  const values = balances.map(({ balance }) => balance);
  const [low, high] = [Math.min(...values), Math.max(...values)];
  const x = (index: number) => MARGIN + (index / Math.max(balances.length - 1, 1)) * (width - MARGIN * 2);
  // A flat line goes through the middle.
  const y = (value: number) => (high === low ? HEIGHT / 2 : MARGIN + ((high - value) / (high - low)) * (HEIGHT - MARGIN * 2));
  const active = activeIndex === undefined ? undefined : balances[activeIndex];
  const change = last.balance - first.balance;

  const linePath = line<Point>((_, index) => x(index), ({ balance }) => y(balance))(balances);
  const areaPath = area<Point>((_, index) => x(index), HEIGHT, ({ balance }) => y(balance))(balances);

  return (
    <figure ref={container} className="space-y-2">
      <figcaption className="flex justify-between gap-4 text-secondary text-sm">
        <span>{active ? formatDate(active.date, "medium") : "Change in the period"}</span>
        <span className="privacy-sensitive font-medium text-primary tabular-nums">
          {active ? formatMoney(active.balance, currency) : `${change > 0 ? "+" : ""}${formatMoney(change, currency)}`}
        </span>
      </figcaption>
      <svg
        width={width}
        height={HEIGHT}
        className="block touch-pan-y"
        aria-hidden="true"
        onPointerMove={({ clientX, currentTarget }) => {
          const position = (clientX - currentTarget.getBoundingClientRect().left - MARGIN) / (width - MARGIN * 2);
          setActiveIndex(Math.max(0, Math.min(balances.length - 1, Math.round(position * (balances.length - 1)))));
        }}
        onPointerLeave={() => setActiveIndex(undefined)}
      >
        {width > 0 && (
          <>
            <path d={areaPath ?? undefined} fill="var(--utility-text-secondary)" opacity={0.15} />
            <path d={linePath ?? undefined} fill="none" stroke="var(--utility-text-secondary)" strokeWidth={3} strokeLinejoin="round" />
            {active && activeIndex !== undefined && (
              <g>
                <line x1={x(activeIndex)} x2={x(activeIndex)} y1={0} y2={HEIGHT} stroke="currentColor" opacity={0.2} />
                <circle cx={x(activeIndex)} cy={y(active.balance)} r={6} fill="var(--utility-text-secondary)" />
              </g>
            )}
          </>
        )}
      </svg>
      <div className="flex justify-between text-secondary text-xs">
        <span>{formatDate(first.date, "medium")}</span>
        <span>{formatDate(last.date, "medium")}</span>
      </div>
    </figure>
  );
}
