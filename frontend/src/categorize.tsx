import { type FormEvent, useState } from "react";
import { Link } from "wouter";
import { type Category, useAutoCategorize, useBulkUpdate, useCategories, useUncategorized } from "./api";
import { formatDate, formatMoney } from "./format";
import { Card, CategoryIcon, ErrorMessage, Message, categoryLabel } from "./ui";

const countOf = (count: number) => `${count} ${count === 1 ? "transaction" : "transactions"}`;

// One group of alike transactions at a time, the largest first.
export function CategorizePage() {
  const [skip, setSkip] = useState(0);
  const { data, error, refetch, isPlaceholderData } = useUncategorized(skip);
  const categories = useCategories();
  const update = useBulkUpdate();
  const auto = useAutoCategorize();
  const [leftOut, setLeftOut] = useState<string[]>([]);
  const [filter, setFilter] = useState("");
  const [notice, setNotice] = useState("");

  const group = data?.group;
  const checkedIds = group?.transactions.map(({ id }) => id).filter((id) => !leftOut.includes(id)) ?? [];
  const busy = update.isPending || isPlaceholderData;

  const parentName = ({ parent_id }: Category) => categories.data?.find(({ id }) => id === parent_id)?.name;
  const matches = (categories.data ?? []).filter((category) =>
    `${parentName(category) ?? ""} ${category.name}`.toLowerCase().includes(filter.trim().toLowerCase()),
  );

  const assign = (ids: string[], category: Category) => {
    if (busy || ids.length === 0) return;
    update.mutate(
      { transaction_ids: ids, category_id: category.id },
      {
        onSuccess: ({ count }) => {
          setNotice(
            count === ids.length
              ? `${countOf(count)} set to ${category.name}.`
              : `${count} of ${countOf(ids.length)} set to ${category.name}. The rest can't be changed here, for example because they may be transfers.`,
          );
          setFilter("");
        },
      },
    );
  };

  const pickOnlyMatch = (event: FormEvent) => {
    event.preventDefault();
    const [only, ...others] = matches;
    if (filter.trim() && only && others.length === 0) assign(checkedIds, only);
  };

  return (
    <div className="space-y-4">
      <title>Categorize | visst</title>
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="font-semibold text-3xl tracking-tight lg:text-4xl">Categorize</h1>
          {data && <p className="text-secondary text-sm">{data.remaining} left</p>}
        </div>
        {data?.can_auto_categorize && data.remaining > 0 && (
          <button type="button" className="control disabled:opacity-50" disabled={auto.isPending || auto.isSuccess} onClick={() => auto.mutate()}>
            Categorize with AI
          </button>
        )}
      </div>

      <output className="block text-secondary text-sm empty:hidden">{notice}</output>
      {auto.data && (
        <output className="block text-secondary text-sm">
          {auto.data.count === 0
            ? "There's nothing left for AI to look at."
            : `AI is looking at ${countOf(auto.data.count)}. Reload in a moment to see the result.`}
        </output>
      )}
      {[update.error, auto.error].map((failure) => failure && <ErrorMessage key={failure.message} error={failure} />)}
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}

      {data && !group && !error && (
        <Card>
          <Message>
            {data.remaining === 0 ? "Everything has a category." : `That was the last group. ${countOf(data.remaining)} left without a category.`}
          </Message>
          <div className="flex justify-center gap-2 pb-4">
            {data.remaining > 0 && skip > 0 && (
              <button type="button" className="control" onClick={() => setSkip(0)}>
                Start over
              </button>
            )}
            <Link href="/transactions" className="control flex items-center">
              Back to transactions
            </Link>
          </div>
        </Card>
      )}

      {data && group && !error && (
        <div className={`grid items-start gap-4 lg:grid-cols-[3fr_2fr] ${busy ? "opacity-60" : ""}`} aria-busy={busy}>
          <Card>
            <div className="mb-3 flex items-start justify-between gap-4">
              <div className="min-w-0">
                <h2 className="break-words font-medium text-lg">{group.name}</h2>
                <p className="text-secondary text-sm">
                  {countOf(group.count)} · {group.type === "income" ? "Income" : "Expense"}
                  {group.count > group.transactions.length && ` · The latest ${group.transactions.length} are shown`}
                </p>
              </div>
              <button
                type="button"
                className="control shrink-0 disabled:opacity-50"
                disabled={busy}
                onClick={() => {
                  setNotice("");
                  setSkip(skip + 1);
                }}
              >
                Skip
              </button>
            </div>
            <ul className="max-h-80 divide-y divide-subdued overflow-y-auto lg:max-h-none">
              {group.transactions.map((transaction) => {
                const { id, name, date, account, amount, currency } = transaction;
                return (
                  <li key={id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm">
                    <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-3">
                      <input
                        type="checkbox"
                        className="size-4 shrink-0"
                        checked={!leftOut.includes(id)}
                        onChange={({ target }) => setLeftOut((ids) => (target.checked ? ids.filter((other) => other !== id) : [...ids, id]))}
                      />
                      <span className="min-w-0">
                        <span className="block truncate">{name}</span>
                        <span className="block truncate text-secondary text-xs">
                          {formatDate(date, "medium")} · {account.name}
                        </span>
                      </span>
                    </label>
                    <span className="privacy-sensitive tabular-nums">{formatMoney(-Number(amount), currency)}</span>
                    {group.transactions.length > 1 && (
                      <select
                        aria-label={`Category for only ${name}, ${formatDate(date, "medium")}`}
                        className="control w-28"
                        value=""
                        disabled={busy}
                        onChange={({ target }) => {
                          const category = categories.data?.find((item) => item.id === target.value);
                          if (category) assign([id], category);
                        }}
                      >
                        <option value="">Only this</option>
                        {categories.data?.map((category) => (
                          <option key={category.id} value={category.id}>
                            {categoryLabel(category)}
                          </option>
                        ))}
                      </select>
                    )}
                  </li>
                );
              })}
            </ul>
          </Card>

          <Card title={checkedIds.length === 0 ? "Select a transaction first" : `Category for ${countOf(checkedIds.length)}`}>
            {categories.error && <ErrorMessage error={categories.error} onRetry={categories.refetch} />}
            <form onSubmit={pickOnlyMatch}>
              <input
                type="search"
                aria-label="Find a category"
                placeholder="Find a category"
                className="control mb-3 w-full"
                value={filter}
                onChange={({ target }) => setFilter(target.value)}
              />
            </form>
            <ul className="flex flex-wrap gap-2">
              {matches.map((category) => (
                <li key={category.id}>
                  <button
                    type="button"
                    className="flex items-center gap-2 rounded-full border border-secondary py-0.5 pr-3 pl-0.5 text-sm hover:bg-surface-hover focus-ring disabled:opacity-50"
                    // Not while saving: disabling the button would lose the keyboard's place.
                    disabled={checkedIds.length === 0}
                    onClick={() => assign(checkedIds, category)}
                  >
                    <CategoryIcon icon={category.icon} color={category.color} />
                    {parentName(category) && <span className="text-secondary">{parentName(category)} /</span>}
                    {category.name}
                  </button>
                </li>
              ))}
            </ul>
            {categories.data && matches.length === 0 && <p className="text-secondary text-sm">No category matches.</p>}
          </Card>
        </div>
      )}
    </div>
  );
}
