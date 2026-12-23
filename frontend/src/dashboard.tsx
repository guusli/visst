import { arc, pie } from "d3-shape";
import { useState } from "react";
import { Link } from "wouter";
import { type Dashboard, useDashboard } from "./api";
import { CashflowChart } from "./cashflow-chart";
import { formatMoney } from "./format";
import { BigMoney, Card, CategoryIcon, ErrorMessage, Message, PeriodSelect, usePeriod } from "./ui";

export const transactionsPath = (categoryId: string, { start_date, end_date }: Dashboard["period"]) =>
  `/transactions?${new URLSearchParams({ category_ids: categoryId, start_date, end_date })}`;

export function DashboardPage() {
  const period = usePeriod();
  const { data, error, refetch, isPlaceholderData } = useDashboard(period ? { period } : {});

  return (
    <div className="space-y-4">
      <title>Dashboard | visst</title>
      <div className="flex items-center justify-between gap-4">
        <h1 className="font-semibold text-3xl tracking-tight lg:text-4xl">Dashboard</h1>
        <PeriodSelect />
      </div>

      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && (
        <div className={`space-y-4 ${isPlaceholderData ? "opacity-60" : ""}`} aria-busy={isPlaceholderData}>
          <Totals dashboard={data} />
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

function Totals({ dashboard: { cashflow, outflows, currency } }: { dashboard: Dashboard }) {
  const node = (id: string) => cashflow.nodes.find((item) => item.id === id)?.value ?? 0;
  // The API gives only the difference between income and spending, as a node of the chart.
  const left = node("surplus_node") - node("deficit_node");
  const income = outflows.total + left;
  const most = Math.max(income, outflows.total);

  return (
    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
      <section data-theme="dark" className="col-span-2 flex flex-col justify-between gap-6 rounded-3xl bg-container p-5 text-primary sm:col-span-1">
        <h2 className="text-secondary text-sm">{left < 0 ? "Spent more than came in" : "Left over"}</h2>
        <p className="text-4xl">
          <BigMoney amount={Math.abs(left)} currency={currency} />
        </p>
      </section>
      <Total label="Spent" amount={outflows.total} share={outflows.total / most} currency={currency} className="bg-lime" />
      <Total label="Earned" amount={income} share={income / most} currency={currency} className="bg-lilac" />
    </div>
  );
}

function Total({
  label,
  amount,
  share,
  currency,
  className,
}: { label: string; amount: number; share: number; currency: string; className: string }) {
  return (
    <section className={`min-w-0 space-y-4 rounded-3xl p-5 text-ink ${className}`}>
      <svg viewBox="0 0 48 48" className="-rotate-90 size-12" fill="none" stroke="currentColor" strokeWidth={5} strokeLinecap="round" aria-hidden="true">
        <circle cx={24} cy={24} r={20} opacity={0.12} />
        {share > 0 && <circle cx={24} cy={24} r={20} pathLength={100} strokeDasharray={`${share * 100} 100`} />}
      </svg>
      <div>
        <p className="truncate text-xl sm:text-2xl">
          <BigMoney amount={amount} currency={currency} />
        </p>
        <h2 className="text-sm opacity-70">{label}</h2>
      </div>
    </section>
  );
}

const slices = pie<{ amount: number }>()
  .value(({ amount }) => amount)
  .sort(null)
  .padAngle(0.05);

const slicePath = arc<{ startAngle: number; endAngle: number; padAngle: number }>().innerRadius(80).outerRadius(100).cornerRadius(8);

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
                  fill={`color-mix(in oklab, ${category.color} 65%, white)`}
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
          <span className="text-3xl">
            <BigMoney amount={active?.amount ?? outflows.total} currency={currency} />
          </span>
          {active && <span className="text-secondary text-sm">{active.percentage}%</span>}
        </div>
      </div>

      <ul className="w-full min-w-0 space-y-1.5">
        {outflows.categories.map((category) => (
          <li key={category.category_id}>
            <Link
              href={transactionsPath(category.category_id, period)}
              className={`flex items-center gap-3 rounded-3xl p-2 pr-4 text-sm transition-colors focus-ring ${active === category ? "bg-lime text-ink" : "bg-container-inset"}`}
              onPointerEnter={() => setActiveId(category.category_id)}
              onPointerLeave={() => setActiveId(undefined)}
              onFocus={() => setActiveId(category.category_id)}
              onBlur={() => setActiveId(undefined)}
            >
              <CategoryIcon large icon={category.icon} color={category.color} />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium">{category.name}</span>
                <span className="block text-xs tabular-nums opacity-70">{category.percentage}% of total</span>
              </span>
              <span className="privacy-sensitive font-medium tabular-nums">{formatMoney(category.amount, currency)}</span>
            </Link>
          </li>
        ))}
      </ul>
    </div>
  );
}
