import { X } from "lucide-react";
import { type FormEvent, useState } from "react";
import { type Split, type TransactionDetails, useCategories, useSplit } from "./api";
import { amountInput, formatMoney } from "./format";
import { ErrorMessage, categoryLabel } from "./ui";

export function SplitParts({
  id,
  currency,
  split: { original, parts },
  canSplit,
  onEdit,
  onOpen,
}: { id: string; currency: string; split: Split; canSplit: boolean; onEdit: () => void; onOpen: (id: string) => void }) {
  const unsplit = useSplit(id);
  const isOriginal = id === original.id;

  return (
    <section className="space-y-2 rounded-2xl border border-secondary p-3 text-sm">
      <h3 className="font-medium">
        {isOriginal ? (
          "Split into"
        ) : (
          <>
            Part of{" "}
            <button type="button" className="underline" onClick={() => onOpen(original.id)}>
              {original.name}
            </button>
            , <span className="privacy-sensitive">{formatMoney(-Number(original.amount), currency)}</span>
          </>
        )}
      </h3>
      {unsplit.error && <ErrorMessage error={unsplit.error} />}
      <ul>
        {parts.map((part) => (
          <li key={part.id}>
            <button
              type="button"
              className="flex w-full items-center gap-4 rounded-2xl px-2 py-1.5 text-left hover:bg-surface-hover focus-ring"
              aria-current={part.id === id}
              onClick={() => onOpen(part.id)}
            >
              <span className="min-w-0 flex-1">
                <span className={`block truncate ${part.id === id ? "font-medium" : ""}`}>{part.name}</span>
                <span className="block truncate text-secondary text-xs">{part.category?.name ?? "Uncategorized"}</span>
              </span>
              <span className="privacy-sensitive tabular-nums">{formatMoney(-Number(part.amount), currency)}</span>
            </button>
          </li>
        ))}
      </ul>
      {canSplit && (
        <div className="flex gap-2">
          <button type="button" className="control flex-1" onClick={onEdit}>
            Change split
          </button>
          <button
            type="button"
            className="control flex-1 disabled:opacity-50"
            disabled={unsplit.isPending}
            onClick={() =>
              window.confirm("Remove the split? The parts are deleted with their notes, tags and attachments, and the original comes back.") &&
              unsplit.mutate(null, { onSuccess: () => onOpen(original.id) })
            }
          >
            Remove split
          </button>
        </div>
      )}
    </section>
  );
}

// Not crypto.randomUUID, which browsers only offer over https.
let addedRows = 0;

type Row = { key: string; id?: string; name: string; amount: string; category_id: string | null };

// The API's four decimals as a whole number, so adding up is exact.
const units = (amount: string) => Math.round(Number(amount) * 10_000);
const fromUnits = (value: number) => amountInput((value / 10_000).toFixed(4));

// Amounts are entered in the direction of the original: a positive part of an
// expense is an expense, a negative one a refund.
export function SplitForm({
  transaction,
  details,
  onCancel,
  onSaved,
}: TransactionDetails & { onCancel: () => void; onSaved: (originalId: string) => void }) {
  const categories = useCategories();
  const save = useSplit(transaction.id);
  const original = details.split?.original ?? transaction;
  const sign = original.amount.startsWith("-") ? -1 : 1;
  const total = units(original.amount) * sign;

  const [rows, setRows] = useState<Row[]>(() =>
    details.split
      ? details.split.parts.map(({ id, name, amount, category }) => ({
          key: id,
          id,
          name,
          amount: fromUnits(units(amount) * sign),
          category_id: category?.id ?? null,
        }))
      : [
          { key: "first", name: transaction.name, amount: "", category_id: transaction.category?.id ?? null },
          { key: "second", name: transaction.name, amount: "", category_id: null },
        ],
  );
  const left = total - rows.reduce((sum, { amount }) => sum + units(amount), 0);

  const change = (key: string, changes: Partial<Row>) =>
    setRows((current) => current.map((row) => (row.key === key ? { ...row, ...changes } : row)));

  const submit = (event: FormEvent) => {
    event.preventDefault();
    save.mutate(
      rows.map(({ id, name, amount, category_id }) => ({ id, name, amount: fromUnits(units(amount) * sign), category_id })),
      { onSuccess: ({ transaction: saved }) => onSaved(saved.id) },
    );
  };

  return (
    <form className="space-y-4" onSubmit={submit}>
      <div>
        <p className="privacy-sensitive font-medium text-2xl">{formatMoney(-Number(original.amount), transaction.currency)}</p>
        <p className="text-secondary text-sm">{original.name}</p>
      </div>
      {save.error && <ErrorMessage error={save.error} />}
      {rows.map((row, index) => (
        <fieldset key={row.key} className="space-y-2 rounded-2xl border border-secondary p-3">
          <legend className="px-1 text-secondary text-xs">Part {index + 1}</legend>
          <div className="flex gap-2">
            <input
              aria-label={`Name of part ${index + 1}`}
              className="control min-w-0 flex-1"
              required
              value={row.name}
              onChange={({ target }) => change(row.key, { name: target.value })}
            />
            {rows.length > 2 && (
              <button
                type="button"
                aria-label={`Remove part ${index + 1}`}
                className="rounded-2xl p-2 hover:bg-surface-hover focus-ring"
                onClick={() => setRows((current) => current.filter(({ key }) => key !== row.key))}
              >
                <X className="size-4" aria-hidden />
              </button>
            )}
          </div>
          <div className="grid grid-cols-2 gap-2">
            <input
              type="number"
              step="any"
              required
              placeholder="Amount"
              aria-label={`Amount of part ${index + 1}`}
              className="control w-full"
              value={row.amount}
              onChange={({ target }) => change(row.key, { amount: target.value })}
            />
            <select
              aria-label={`Category of part ${index + 1}`}
              className="control w-full"
              value={row.category_id ?? ""}
              onChange={({ target }) => change(row.key, { category_id: target.value || null })}
            >
              <option value="">Uncategorized</option>
              {(categories.data ?? []).map((category) => (
                <option key={category.id} value={category.id}>
                  {categoryLabel(category)}
                </option>
              ))}
            </select>
          </div>
        </fieldset>
      ))}
      <button
        type="button"
        className="control w-full"
        onClick={() =>
          setRows((current) => [
            ...current,
            { key: `added-${addedRows++}`, name: original.name, amount: left > 0 ? fromUnits(left) : "", category_id: null },
          ])
        }
      >
        Add part
      </button>
      <div className="flex min-h-9 items-center justify-between gap-4 text-sm">
        <output>
          {left === 0
            ? "Adds up"
            : `${left > 0 ? "Left to divide" : "Too much"}: ${formatMoney(Math.abs(left) / 10_000, transaction.currency)}`}
        </output>
        {left !== 0 && (
          <button
            type="button"
            className="text-secondary underline"
            onClick={() => {
              const last = rows.at(-1);
              if (last) change(last.key, { amount: fromUnits(units(last.amount) + left) });
            }}
          >
            Adjust the last part
          </button>
        )}
      </div>
      <div className="flex gap-2">
        <button type="button" className="control flex-1" onClick={onCancel}>
          Cancel
        </button>
        <button
          type="submit"
          className="button-bg-primary h-11 flex-1 rounded-full font-medium text-inverse text-sm focus-ring disabled:opacity-50"
          disabled={left !== 0 || save.isPending}
        >
          Save split
        </button>
      </div>
    </form>
  );
}
