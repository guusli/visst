import type { InputHTMLAttributes, ReactNode } from "react";
import {
  type TransactionChanges,
  type TransactionDetails,
  useCategories,
  useDeleteTransaction,
  useMerchants,
  useTags,
  useTransaction,
} from "./api";
import { formatDate, formatMoney } from "./format";
import { Drawer, ErrorMessage, Field, Message, MultiSelect, categoryLabel } from "./ui";

type Save = (changes: TransactionChanges) => void;

export function TransactionDrawer({
  id,
  saveError,
  onSave,
  onClose,
}: { id: string; saveError: Error | null; onSave: Save; onClose: () => void }) {
  const { data, error, refetch } = useTransaction(id);

  return (
    <Drawer title="Transaction" onClose={onClose}>
      {saveError && <ErrorMessage error={saveError} />}
      {error && !data && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && <Details {...data} onSave={onSave} onClose={onClose} />}
    </Drawer>
  );
}

function Details({ transaction, details, onSave, onClose }: TransactionDetails & { onSave: Save; onClose: () => void }) {
  const categories = useCategories();
  const merchants = useMerchants();
  const tags = useTags();
  const remove = useDeleteTransaction();

  const { id, name, date, currency, account, category, merchant, pending } = transaction;
  const locked = (field: TransactionDetails["details"]["editable_fields"][number]) => !details.editable_fields.includes(field);
  const income = transaction.amount.startsWith("-");
  // The API sends four decimals; the field shows only the ones in use, and at least two.
  const amount = transaction.amount.replace("-", "").replace(/0{1,2}$/, "");
  const tagIds = details.tags.map((tag) => tag.id);
  const saveAmount = (value: string, isIncome: boolean) => onSave({ amount: `${isIncome ? "-" : ""}${value}` });

  return (
    <div className="space-y-4">
      <div>
        <p className="privacy-sensitive font-medium text-2xl">{formatMoney(-Number(transaction.amount), currency)}</p>
        <p className="text-secondary text-sm">
          {formatDate(date)} · {account.name}
          {pending && " · Pending"}
        </p>
      </div>

      {remove.error && <ErrorMessage error={remove.error} />}

      <Field label="Name">
        <SavedInput required value={name} disabled={locked("name")} onSave={(value) => onSave({ name: value })} />
      </Field>
      <Field label="Date">
        <SavedInput type="date" required value={date} disabled={locked("date")} onSave={(value) => onSave({ date: value })} />
      </Field>
      <div className="grid grid-cols-2 gap-2">
        <Field label="Type">
          <select
            className="control w-full disabled:opacity-50"
            value={income ? "income" : "expense"}
            disabled={locked("amount")}
            onChange={({ target }) => saveAmount(amount, target.value === "income")}
          >
            <option value="expense">Expense</option>
            <option value="income">Income</option>
          </select>
        </Field>
        <Field label={`Amount (${currency})`}>
          <SavedInput
            type="number"
            min="0"
            step="any"
            required
            value={amount}
            disabled={locked("amount")}
            onSave={(value) => saveAmount(value, income)}
          />
        </Field>
      </div>
      <Field label="Category">
        <select
          className="control w-full disabled:opacity-50"
          value={category?.id ?? ""}
          disabled={locked("category_id")}
          onChange={({ target }) => onSave({ category_id: target.value || null })}
        >
          <option value="">{transaction.transfer ? "Transfer" : "Uncategorized"}</option>
          {(categories.data ?? (category ? [category] : [])).map((item) => (
            <option key={item.id} value={item.id}>
              {categoryLabel(item)}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Merchant">
        <select
          className="control w-full disabled:opacity-50"
          value={merchant?.id ?? ""}
          disabled={locked("merchant_id")}
          onChange={({ target }) => onSave({ merchant_id: target.value || null })}
        >
          <option value="">None</option>
          {(merchants.data ?? (merchant ? [merchant] : [])).map((item) => (
            <option key={item.id} value={item.id}>
              {item.name}
            </option>
          ))}
        </select>
      </Field>
      <div className="space-y-2">
        <MultiSelect
          label="Tags"
          disabled={locked("tag_ids")}
          options={(tags.data ?? details.tags).map((tag) => ({ value: tag.id, label: tag.name }))}
          selected={tagIds}
          onChange={(selected) =>
            onSave({
              add_tag_ids: selected.filter((tagId) => !tagIds.includes(tagId)),
              remove_tag_ids: tagIds.filter((tagId) => !selected.includes(tagId)),
            })
          }
        />
        {details.tags.length > 0 && (
          <ul className="flex flex-wrap gap-1">
            {details.tags.map((tag) => (
              <li
                key={tag.id}
                className="rounded-full px-2 py-0.5 text-xs"
                style={{ backgroundColor: `color-mix(in oklab, ${tag.color} 20%, transparent)` }}
              >
                {tag.name}
              </li>
            ))}
          </ul>
        )}
      </div>
      <Field label="Notes">
        <textarea
          key={details.notes}
          rows={4}
          className="control h-auto w-full py-2 disabled:opacity-50"
          defaultValue={details.notes}
          disabled={locked("notes")}
          onBlur={({ target }) => target.value !== details.notes && onSave({ notes: target.value })}
        />
      </Field>

      <Toggle
        label="Exclude"
        checked={transaction.excluded}
        disabled={locked("excluded")}
        onChange={(excluded) => onSave({ excluded })}
      >
        Leave it out of all totals and reports.
      </Toggle>
      <Toggle label="One-time" checked={details.one_time} disabled={locked("one_time")} onChange={(one_time) => onSave({ one_time })}>
        Leave it out of income and spending on the dashboard.
      </Toggle>

      <div className="flex items-center justify-between gap-4 border-secondary border-t pt-4 text-sm">
        <a href={`/transactions/${id}`} className="text-secondary underline">
          Attachments, transfers and more in the full app
        </a>
        {details.can_delete && (
          <button
            type="button"
            className="control shrink-0 text-destructive disabled:opacity-50"
            disabled={remove.isPending}
            onClick={() => window.confirm(`Delete "${name}"? This can't be undone.`) && remove.mutate(id, { onSuccess: onClose })}
          >
            Delete
          </button>
        )}
      </div>
    </div>
  );
}

function Toggle({
  label,
  checked,
  disabled,
  onChange,
  children,
}: { label: string; checked: boolean; disabled: boolean; onChange: (checked: boolean) => void; children: ReactNode }) {
  return (
    <label className="flex items-center justify-between gap-4 text-sm has-[:disabled]:opacity-50">
      <span>
        {label}
        <span className="block text-secondary text-xs">{children}</span>
      </span>
      <input type="checkbox" className="size-5 shrink-0" checked={checked} disabled={disabled} onChange={({ target }) => onChange(target.checked)} />
    </label>
  );
}

// Saves on Enter or when it loses focus. An unusable value is put back.
function SavedInput({
  value,
  onSave,
  ...props
}: Omit<InputHTMLAttributes<HTMLInputElement>, "value"> & { value: string; onSave: (value: string) => void }) {
  return (
    <input
      {...props}
      key={value}
      defaultValue={value}
      className="control w-full disabled:opacity-50"
      onKeyDown={({ key, currentTarget }) => key === "Enter" && currentTarget.blur()}
      onBlur={({ target }) => {
        if (!target.value.trim() || !target.checkValidity()) target.value = value;
        else if (target.value !== value) onSave(target.value);
      }}
    />
  );
}
