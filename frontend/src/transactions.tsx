import { ArrowRightLeft, ChevronDown } from "lucide-react";
import { useEffect, useState } from "react";
import { useSearchParams } from "wouter";
import {
  type Category,
  type Transaction,
  type TransactionQuery,
  useAccounts,
  useCategories,
  useSetCategory,
  useTransactions,
} from "./api";
import { formatDate, formatMoney } from "./format";
import { Card, CategoryIcon, ErrorMessage, Message, MultiSelect, categoryLabel } from "./ui";

const TYPES = [
  { value: "income", label: "Income" },
  { value: "expense", label: "Expense" },
  { value: "transfer", label: "Transfer" },
];
const STATUSES = [
  { value: "confirmed", label: "Confirmed" },
  { value: "pending", label: "Pending" },
];
const UNCATEGORIZED = { value: "uncategorized", label: "Uncategorized" };

export function TransactionsPage() {
  const [params, setParams] = useSearchParams();
  const accounts = useAccounts();
  const categories = useCategories();

  const query = {
    search: params.get("search") ?? undefined,
    start_date: params.get("start_date") ?? undefined,
    end_date: params.get("end_date") ?? undefined,
    "account_ids[]": params.getAll("account_ids"),
    "category_ids[]": params.getAll("category_ids"),
    // The API refuses values it doesn't know, so an edited address shows its message.
    "types[]": params.getAll("types") as TransactionQuery["types[]"],
    "status[]": params.getAll("status") as TransactionQuery["status[]"],
    page: Number(params.get("page")) || undefined,
  };
  const { data, error, refetch, isPlaceholderData } = useTransactions(query);

  const setFilter = (name: string, value: string | string[], options?: { replace: boolean }) =>
    setParams((current) => {
      const next = new URLSearchParams(current);
      next.delete("page");
      next.delete(name);
      for (const item of [value].flat()) if (item) next.append(name, item);
      return next;
    }, options);

  const setPage = (page: number) => {
    setParams((current) => {
      const next = new URLSearchParams(current);
      next.set("page", String(page));
      return next;
    });
    window.scrollTo(0, 0);
  };

  const filtered = [...params.keys()].some((name) => name !== "page");
  const days = Map.groupBy(data?.transactions ?? [], ({ date }) => date);

  return (
    <div className="space-y-4">
      <title>Transactions | visst</title>
      <h1 className="font-medium text-xl lg:text-3xl">Transactions</h1>

      <search className="flex flex-wrap items-center gap-2">
        <SearchField value={query.search ?? ""} onChange={(value) => setFilter("search", value, { replace: true })} />
        <input
          type="date"
          aria-label="From"
          className="control"
          value={query.start_date ?? ""}
          max={query.end_date}
          onChange={({ target }) => setFilter("start_date", target.value)}
        />
        <input
          type="date"
          aria-label="To"
          className="control"
          value={query.end_date ?? ""}
          min={query.start_date}
          onChange={({ target }) => setFilter("end_date", target.value)}
        />
        <MultiSelect
          label="Accounts"
          options={(accounts.data ?? []).map(({ id, name }) => ({ value: id, label: name }))}
          selected={query["account_ids[]"]}
          onChange={(value) => setFilter("account_ids", value)}
        />
        <MultiSelect
          label="Categories"
          options={[UNCATEGORIZED, ...(categories.data ?? []).map((category) => ({ value: category.id, label: categoryLabel(category) }))]}
          selected={query["category_ids[]"]}
          onChange={(value) => setFilter("category_ids", value)}
        />
        <MultiSelect label="Type" options={TYPES} selected={params.getAll("types")} onChange={(value) => setFilter("types", value)} />
        <MultiSelect label="Status" options={STATUSES} selected={params.getAll("status")} onChange={(value) => setFilter("status", value)} />
        {filtered && (
          <button type="button" className="px-2 text-secondary text-sm underline" onClick={() => setParams({})}>
            Clear filters
          </button>
        )}
      </search>

      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && !error && (
        <Card>
          <div className={isPlaceholderData ? "opacity-60" : ""} aria-busy={isPlaceholderData}>
            {data.transactions.length === 0 && <Message>{filtered ? "No transactions match these filters." : "No transactions yet."}</Message>}
            {[...days].map(([date, transactions]) => (
              <section key={date} className="mb-4">
                <h2 className="rounded-lg bg-container-inset px-3 py-2 font-medium text-secondary text-xs">{formatDate(date)}</h2>
                <ul className="divide-y divide-subdued">
                  {transactions.map((transaction) => (
                    <TransactionRow key={transaction.id} transaction={transaction} categories={categories.data ?? []} />
                  ))}
                </ul>
              </section>
            ))}
            <Pages {...data.pagination} onChange={setPage} />
          </div>
        </Card>
      )}
    </div>
  );
}

function SearchField({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const [text, setText] = useState(value);
  useEffect(() => setText(value), [value]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: only typing restarts the wait, not a new callback
  useEffect(() => {
    if (text === value) return;
    const timer = setTimeout(() => onChange(text), 300);
    return () => clearTimeout(timer);
  }, [text]);

  return (
    <input
      type="search"
      aria-label="Search"
      placeholder="Search name or notes"
      className="control w-full sm:w-56"
      value={text}
      onChange={({ target }) => setText(target.value)}
    />
  );
}

function TransactionRow({ transaction, categories }: { transaction: Transaction; categories: Category[] }) {
  const { name, account, merchant, pending, excluded, currency } = transaction;
  const amount = -Number(transaction.amount);

  return (
    <li className="px-3 py-3">
      <div className={`flex items-center gap-3 ${excluded ? "opacity-50" : ""}`}>
        {merchant?.logo_url ? (
          <img src={merchant.logo_url} alt="" loading="lazy" className="size-9 shrink-0 rounded-full border border-secondary" />
        ) : (
          <span
            aria-hidden="true"
            className="flex size-9 shrink-0 items-center justify-center rounded-full bg-container-inset font-medium text-secondary text-sm"
          >
            {name.slice(0, 1).toUpperCase()}
          </span>
        )}
        <div className="grid min-w-0 flex-1 gap-x-4 gap-y-1 sm:grid-cols-[1fr_14rem] sm:items-center">
          <div className="min-w-0">
            <p className="truncate font-medium text-sm">{name}</p>
            <p className="truncate text-secondary text-xs">
              {account.name}
              {pending && " · Pending"}
              {excluded && " · Excluded"}
            </p>
          </div>
          <CategoryPicker transaction={transaction} categories={categories} />
        </div>
        <span className={`privacy-sensitive shrink-0 text-right font-medium text-sm tabular-nums sm:w-32 ${amount > 0 ? "text-green-600" : ""}`}>
          {amount > 0 && "+"}
          {formatMoney(amount, currency)}
        </span>
      </div>
    </li>
  );
}

function CategoryPicker({ transaction, categories }: { transaction: Transaction; categories: Category[] }) {
  const { mutate, isPending, variables, error } = useSetCategory();
  const { category, can_categorize, transfer, name, id } = transaction;
  const shown = isPending ? (categories.find((item) => item.id === variables.categoryId) ?? null) : category;

  return (
    <div className="min-w-0">
      <div className="relative inline-flex max-w-full items-center gap-2 rounded-full pr-2 text-sm has-[select:enabled]:hover:bg-surface-hover has-[select:focus-visible]:outline-2">
        {!shown && transfer ? (
          <span className="flex size-7 shrink-0 items-center justify-center text-secondary">
            <ArrowRightLeft className="size-4" aria-hidden />
          </span>
        ) : (
          <CategoryIcon icon={shown?.icon ?? "circle-dashed"} color={shown?.color ?? "var(--color-gray-500)"} />
        )}
        <span className="truncate">{shown?.name ?? (transfer ? "Transfer" : "Uncategorized")}</span>
        {can_categorize && (
          <>
            <ChevronDown className="size-3.5 shrink-0 text-subdued" aria-hidden />
            {/* Invisible on top of the label: the browser's own list works with keyboard and on phones. */}
            <select
              aria-label={`Category for ${name}`}
              className="absolute inset-0 w-full cursor-pointer bg-container text-primary opacity-0"
              value={shown?.id ?? ""}
              disabled={isPending}
              onChange={({ target }) => mutate({ id, categoryId: target.value || null })}
            >
              <option value="">Uncategorized</option>
              {categories.map((item) => (
                <option key={item.id} value={item.id}>
                  {categoryLabel(item)}
                </option>
              ))}
            </select>
          </>
        )}
      </div>
      {error && (
        <p role="alert" className="text-destructive text-xs">
          {error.message}
        </p>
      )}
    </div>
  );
}

function Pages({
  page,
  total_pages,
  total_count,
  onChange,
}: { page: number; total_pages: number; total_count: number; onChange: (page: number) => void }) {
  if (total_pages < 2) return null;

  return (
    <nav aria-label="Pages" className="flex items-center justify-between gap-4 pt-2 text-sm">
      <button type="button" className="control disabled:opacity-50" disabled={page <= 1} onClick={() => onChange(page - 1)}>
        Previous
      </button>
      <span className="text-secondary">
        Page {page} of {total_pages}, {total_count.toLocaleString()} transactions
      </span>
      <button type="button" className="control disabled:opacity-50" disabled={page >= total_pages} onClick={() => onChange(page + 1)}>
        Next
      </button>
    </nav>
  );
}
