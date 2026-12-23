import { ArrowRightLeft, ChevronDown } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "wouter";
import {
  type Category,
  type Transaction,
  type TransactionQuery,
  useAccounts,
  useCategories,
  useTransactions,
  useUpdateTransaction,
} from "./api";
import { BulkBar } from "./bulk-edit";
import { formatDate, formatMoney } from "./format";
import { TransactionDrawer } from "./transaction-drawer";
import { Card, CategoryIcon, ErrorMessage, Message, MultiSelect, Pages, categoryLabel } from "./ui";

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
  return (
    <div className="space-y-4">
      <title>Transactions | visst</title>
      <div className="flex flex-wrap items-center gap-2">
        <h1 className="mr-auto w-full font-medium text-xl sm:w-auto lg:text-3xl">Transactions</h1>
        <Link href="/categories" className="control flex items-center">
          Edit categories
        </Link>
        <Link href="/categorize" className="control flex items-center">
          Categorize
        </Link>
      </div>
      <Transactions />
    </div>
  );
}

// The filters and the list, for every account or for one.
export function Transactions({ accountId }: { accountId?: string }) {
  const [params, setParams] = useSearchParams();
  const accounts = useAccounts();
  const categories = useCategories();

  const query = {
    search: params.get("search") ?? undefined,
    start_date: params.get("start_date") ?? undefined,
    end_date: params.get("end_date") ?? undefined,
    "account_ids[]": accountId ? [accountId] : params.getAll("account_ids"),
    "category_ids[]": params.getAll("category_ids"),
    // The API refuses values it doesn't know, so an edited address shows its message.
    "types[]": params.getAll("types") as TransactionQuery["types[]"],
    "status[]": params.getAll("status") as TransactionQuery["status[]"],
    page: Number(params.get("page")) || undefined,
  };
  const { data, error, refetch, isPlaceholderData } = useTransactions(query);

  const update = useUpdateTransaction();
  const openId = params.get("transaction");
  const [notice, setNotice] = useState("");

  const setOpenId = (id: string | null) => {
    // Kept on closing: a save started by closing can still fail.
    if (id) update.reset();
    setParams((current) => {
      const next = new URLSearchParams(current);
      if (id) next.set("transaction", id);
      else next.delete("transaction");
      return next;
    });
  };

  // Only rows on screen count as selected, so nothing hidden gets changed.
  const [checkedIds, setCheckedIds] = useState<string[]>([]);
  const rowIds = data?.transactions.map(({ id }) => id) ?? [];
  const selectedIds = rowIds.filter((id) => checkedIds.includes(id));

  const setFilter = (name: string, value: string | string[], options?: { replace: boolean }) =>
    setParams((current) => {
      const next = new URLSearchParams(current);
      next.delete("page");
      next.delete(name);
      for (const item of [value].flat()) if (item) next.append(name, item);
      return next;
    }, options);

  const list = useRef<HTMLDivElement>(null);
  const setPage = (page: number) => {
    setParams((current) => {
      const next = new URLSearchParams(current);
      next.set("page", String(page));
      return next;
    });
    list.current?.scrollIntoView();
  };

  // The period belongs to the chart on an account's page.
  const clearFilters = () => setParams((current) => new URLSearchParams([...current].filter(([name]) => name === "period")));
  const filtered = [...params.keys()].some((name) => !["page", "transaction", "period"].includes(name));
  const days = Map.groupBy(data?.transactions ?? [], ({ date }) => date);

  return (
    <div className="space-y-4">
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
        {!accountId && (
          <MultiSelect
            label="Accounts"
            options={(accounts.data ?? []).map(({ id, name }) => ({ value: id, label: name }))}
            selected={query["account_ids[]"]}
            onChange={(value) => setFilter("account_ids", value)}
          />
        )}
        <MultiSelect
          label="Categories"
          options={[UNCATEGORIZED, ...(categories.data ?? []).map((category) => ({ value: category.id, label: categoryLabel(category) }))]}
          selected={query["category_ids[]"]}
          onChange={(value) => setFilter("category_ids", value)}
        />
        <MultiSelect label="Type" options={TYPES} selected={params.getAll("types")} onChange={(value) => setFilter("types", value)} />
        <MultiSelect label="Status" options={STATUSES} selected={params.getAll("status")} onChange={(value) => setFilter("status", value)} />
        {filtered && (
          <button type="button" className="px-2 text-secondary text-sm underline" onClick={clearFilters}>
            Clear filters
          </button>
        )}
      </search>

      <output className="block text-secondary text-sm empty:hidden">{notice}</output>
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {update.error && !openId && <ErrorMessage error={update.error} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && !error && (
        <Card>
          <div ref={list} className={isPlaceholderData ? "opacity-60" : ""} aria-busy={isPlaceholderData}>
            {data.transactions.length === 0 && <Message>{filtered ? "No transactions match these filters." : "No transactions yet."}</Message>}
            {rowIds.length > 0 && (
              <label className="mb-2 inline-flex cursor-pointer items-center gap-3 px-3 text-secondary text-sm">
                <input
                  type="checkbox"
                  className="size-4"
                  checked={selectedIds.length === rowIds.length}
                  onChange={({ target }) => setCheckedIds(target.checked ? rowIds : [])}
                />
                Select all on this page
              </label>
            )}
            {[...days].map(([date, transactions]) => (
              <section key={date} className="mb-4">
                <h2 className="rounded-lg bg-container-inset px-3 py-2 font-medium text-secondary text-xs">{formatDate(date)}</h2>
                <ul className="divide-y divide-subdued">
                  {transactions.map((transaction) => (
                    <TransactionRow
                      key={transaction.id}
                      transaction={transaction}
                      hinted={data.transfer_hints.includes(transaction.id)}
                      categories={categories.data ?? []}
                      selected={checkedIds.includes(transaction.id)}
                      onSelect={(selected) => {
                        setNotice("");
                        setCheckedIds((ids) => (selected ? [...ids, transaction.id] : ids.filter((id) => id !== transaction.id)));
                      }}
                      onOpen={() => setOpenId(transaction.id)}
                    />
                  ))}
                </ul>
              </section>
            ))}
            <Pages {...data.pagination} noun="transactions" onChange={setPage} />
          </div>
        </Card>
      )}

      {selectedIds.length > 0 && (
        <BulkBar
          ids={selectedIds}
          onClear={() => setCheckedIds([])}
          onDone={(message) => {
            setCheckedIds([]);
            setNotice(message);
          }}
        />
      )}
      {openId && (
        <TransactionDrawer
          key={openId}
          id={openId}
          saveError={update.error}
          onSave={(changes) => update.mutate({ id: openId, changes })}
          onOpen={setOpenId}
          onClose={() => setOpenId(null)}
        />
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

function TransactionRow({
  transaction,
  hinted,
  categories,
  selected,
  onSelect,
  onOpen,
}: {
  transaction: Transaction;
  hinted: boolean;
  categories: Category[];
  selected: boolean;
  onSelect: (selected: boolean) => void;
  onOpen: () => void;
}) {
  const { name, account, merchant, pending, excluded, split_part, transfer_suggested, possible_duplicate, currency } = transaction;
  const amount = -Number(transaction.amount);

  return (
    <li className="relative rounded-lg px-3 py-3 hover:bg-surface-hover">
      <div className={`flex items-center gap-3 ${excluded ? "opacity-50" : ""}`}>
        <input
          type="checkbox"
          aria-label={`Select ${name}`}
          className="relative z-10 size-4 shrink-0"
          checked={selected}
          onChange={({ target }) => onSelect(target.checked)}
        />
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
            {/* The button covers the whole row, below the checkbox and the category. */}
            <button
              type="button"
              className="block max-w-full truncate text-left font-medium text-sm outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:outline-2 focus-visible:after:outline-(--color-focus-ring)"
              onClick={onOpen}
            >
              {name}
            </button>
            <p className="break-words text-secondary text-xs">
              {account.name}
              {pending && " · Pending"}
              {possible_duplicate && " · Duplicate?"}
              {(transfer_suggested || hinted) && " · Transfer?"}
              {split_part && " · Split"}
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
  const { mutate, isPending, variables, error } = useUpdateTransaction();
  const { category, can_categorize, transfer, name, id } = transaction;
  const shown = isPending ? (categories.find((item) => item.id === variables.changes.category_id) ?? null) : category;

  return (
    <div className="min-w-0">
      <div className="relative z-10 inline-flex max-w-full items-center gap-2 rounded-full pr-2 text-sm has-[select:enabled]:hover:bg-surface-hover has-[select:focus-visible]:outline-2">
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
              onChange={({ target }) => mutate({ id, changes: { category_id: target.value || null } })}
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
