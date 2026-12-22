import { arc, pie } from "d3-shape";
import { useState } from "react";
import { Link, useSearchParams } from "wouter";
import { type Dashboard, type PeriodKey, useDashboard, useMe } from "./api";
import { CashflowChart } from "./cashflow-chart";
import { formatMoney } from "./format";
import { Card, CategoryIcon, ErrorMessage, Message } from "./ui";

const PERIODS: Record<PeriodKey, string> = {
  last_day: "Last day",
  current_week: "Current week",
  last_7_days: "Last 7 days",
  current_month: "Current month",
  last_month: "Last month",
  last_30_days: "Last 30 days",
  last_90_days: "Last 90 days",
  current_year: "Current year",
  last_365_days: "Last 365 days",
  last_5_years: "Last 5 years",
  last_10_years: "Last 10 years",
  all_time: "All time",
};

export const transactionsPath = (categoryId: string, { start_date, end_date }: Dashboard["period"]) =>
  `/transactions?${new URLSearchParams({ category_ids: categoryId, start_date, end_date })}`;

export function DashboardPage() {
  const [params, setParams] = useSearchParams();
  const me = useMe();
  const requested = params.get("period");
  const period = requested && requested in PERIODS ? (requested as PeriodKey) : undefined;
  const { data, error, refetch, isPlaceholderData } = useDashboard(period ? { period } : {});

  return (
    <div className="space-y-4">
      <title>Dashboard | visst</title>
      <div className="flex items-center justify-between gap-4">
        <h1 className="font-medium text-xl lg:text-3xl">Dashboard</h1>
        <select
          aria-label="Period"
          className="control"
          value={period ?? me.data?.default_period ?? ""}
          onChange={({ target }) => setParams({ period: target.value })}
        >
          {Object.entries(PERIODS).map(([key, label]) => (
            <option key={key} value={key}>
              {label}
            </option>
          ))}
        </select>
      </div>

      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && (
        <div className={`space-y-4 ${isPlaceholderData ? "opacity-60" : ""}`} aria-busy={isPlaceholderData}>
          <Card title="Cashflow">
            {data.cashflow.links.length > 0 ? <CashflowChart dashboard={data} /> : <Message>No cash flow in this period.</Message>}
          </Card>
          <Card title="Outflows">
            {data.outflows.categories.length > 0 ? <Outflows dashboard={data} /> : <Message>No outflows in this period.</Message>}
          </Card>
        </div>
      )}
    </div>
  );
}

const slices = pie<{ amount: number }>()
  .value(({ amount }) => amount)
  .sort(null)
  .padAngle(0.01);

const slicePath = arc<{ startAngle: number; endAngle: number; padAngle: number }>().innerRadius(86).outerRadius(100).cornerRadius(3);

function Outflows({ dashboard: { outflows, currency, period } }: { dashboard: Dashboard }) {
  const [activeId, setActiveId] = useState<string>();
  const active = outflows.categories.find(({ category_id }) => category_id === activeId);

  return (
    <div className="flex flex-col items-center gap-8 md:flex-row">
      <div className="relative w-64 shrink-0">
        <svg viewBox="-104 -104 208 208" aria-hidden="true">
          {slices(outflows.categories).map((slice, index) => {
            const category = outflows.categories[index];
            return (
              category && (
                <path
                  key={category.category_id}
                  d={slicePath(slice) ?? undefined}
                  fill={category.color}
                  className="transition-opacity"
                  opacity={active && active !== category ? 0.2 : 1}
                  onPointerEnter={() => setActiveId(category.category_id)}
                  onPointerLeave={() => setActiveId(undefined)}
                />
              )
            );
          })}
        </svg>
        <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-1 px-10 text-center">
          <span className="text-secondary text-sm">{active?.name ?? "Total outflows"}</span>
          <span className="privacy-sensitive font-medium text-2xl">{formatMoney(active?.amount ?? outflows.total, currency)}</span>
          {active && <span className="text-secondary text-sm">{active.percentage}%</span>}
        </div>
      </div>

      <ul className="w-full min-w-0 divide-y divide-subdued">
        {outflows.categories.map((category) => (
          <li key={category.category_id}>
            <Link
              href={transactionsPath(category.category_id, period)}
              className="flex items-center gap-3 rounded-lg px-2 py-2.5 text-sm hover:bg-surface-hover focus-ring"
              onPointerEnter={() => setActiveId(category.category_id)}
              onPointerLeave={() => setActiveId(undefined)}
              onFocus={() => setActiveId(category.category_id)}
              onBlur={() => setActiveId(undefined)}
            >
              <CategoryIcon icon={category.icon} color={category.color} />
              <span className="min-w-0 flex-1 truncate font-medium">{category.name}</span>
              <span className="privacy-sensitive font-medium tabular-nums">{formatMoney(category.amount, currency)}</span>
              <span className="w-14 text-right text-secondary tabular-nums">{category.percentage}%</span>
            </Link>
          </li>
        ))}
      </ul>
    </div>
  );
}
