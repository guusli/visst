import { useState } from "react";
import {
  type TransactionChanges,
  type TransactionDetails,
  useCategories,
  useDeleteTransaction,
  useMerchants,
  useTags,
  useTransaction,
  useUnlockTransaction,
} from "./api";
import { Attachments } from "./attachments";
import { Duplicate, MergeForm } from "./duplicate";
import { amountInput, formatDate, formatMoney } from "./format";
import { SplitForm, SplitParts } from "./split";
import { Transfer, TransferForm } from "./transfer";
import { shownColor } from "./palette";
import { Drawer, ErrorMessage, Field, Message, MultiSelect, SavedInput, SavedNotes, Toggle, categoryLabel } from "./ui";

const TITLES = { details: "Transaction", split: "Split transaction", transfer: "Link as a transfer", merge: "Merge with the booked copy" };
type View = keyof typeof TITLES;

type Save = (changes: TransactionChanges) => void;

export function TransactionDrawer({
  id,
  saveError,
  onSave,
  onOpen,
  onClose,
}: { id: string; saveError: Error | null; onSave: Save; onOpen: (id: string) => void; onClose: () => void }) {
  const [view, setView] = useState<View>("details");
  const showDetails = () => setView("details");
  const { data, error, refetch } = useTransaction(id);

  return (
    <Drawer title={TITLES[view]} onClose={onClose}>
      {saveError && <ErrorMessage error={saveError} />}
      {error && !data && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && view === "split" && (
        <SplitForm
          {...data}
          onCancel={showDetails}
          onSaved={(originalId) => {
            showDetails();
            onOpen(originalId);
          }}
        />
      )}
      {data && view === "transfer" && <TransferForm {...data} onDone={showDetails} />}
      {data && view === "merge" && <MergeForm {...data} onCancel={showDetails} onMerged={onOpen} />}
      {data && view === "details" && <Details {...data} onSave={onSave} onView={setView} onOpen={onOpen} onClose={onClose} />}
    </Drawer>
  );
}

function Details({
  transaction,
  details,
  onSave,
  onView,
  onOpen,
  onClose,
}: TransactionDetails & { onSave: Save; onView: (view: View) => void; onOpen: (id: string) => void; onClose: () => void }) {
  const categories = useCategories();
  const merchants = useMerchants();
  const tags = useTags();
  const remove = useDeleteTransaction();
  const unlock = useUnlockTransaction(transaction.id);

  const { id, name, date, currency, account, category, merchant, pending } = transaction;
  const locked = (field: TransactionDetails["details"]["editable_fields"][number]) => !details.editable_fields.includes(field);
  const income = transaction.amount.startsWith("-");
  const amount = amountInput(transaction.amount.replace("-", ""));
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
      <Duplicate transaction={transaction} details={details} onOpen={onOpen} />
      <Transfer transaction={transaction} details={details} onLink={() => onView("transfer")} onOpen={onOpen} />
      {details.split && (
        <SplitParts
          id={id}
          currency={currency}
          split={details.split}
          canSplit={details.can_split}
          onEdit={() => onView("split")}
          onOpen={onOpen}
        />
      )}
      <div className="flex flex-wrap gap-2 empty:hidden">
        {!details.split && details.can_split && (
          <button type="button" className="control flex-1 whitespace-nowrap" onClick={() => onView("split")}>
            Split into parts
          </button>
        )}
        {details.can_link_transfer && !details.transfer_hint && (
          <button type="button" className="control flex-1 whitespace-nowrap" onClick={() => onView("transfer")}>
            Link as a transfer
          </button>
        )}
        {details.can_merge && !details.possible_duplicate && (
          <button type="button" className="control flex-1 whitespace-nowrap" onClick={() => onView("merge")}>
            Merge with the booked copy
          </button>
        )}
      </div>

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
                style={{ backgroundColor: `color-mix(in oklab, ${shownColor(tag.color)} 40%, transparent)` }}
              >
                {tag.name}
              </li>
            ))}
          </ul>
        )}
      </div>
      <Field label="Notes">
        <SavedNotes value={details.notes} disabled={locked("notes")} onSave={(notes) => onSave({ notes })} />
      </Field>

      <Attachments transactionId={id} details={details} />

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

      {unlock.error && <ErrorMessage error={unlock.error} />}
      {details.can_unlock && (
        <section className="space-y-2 rounded-2xl border border-secondary p-3 text-sm">
          <h3 className="font-medium">Your changes are kept</h3>
          <p className="text-secondary">Bank sync doesn't update this transaction, because someone edited it.</p>
          <button
            type="button"
            className="control w-full disabled:opacity-50"
            disabled={unlock.isPending}
            onClick={() => window.confirm("Let bank sync update it again? The next sync may replace your changes.") && unlock.mutate()}
          >
            Let bank sync update it
          </button>
        </section>
      )}

      <div className="flex items-center justify-between gap-4 border-secondary border-t pt-4 text-sm">
        <a href={`/transactions/${id}`} className="text-secondary underline">
          Open in the full app
        </a>
        {details.can_delete && (
          <button
            type="button"
            className="control shrink-0 text-destructive disabled:opacity-50"
            disabled={remove.isPending}
            onClick={() => window.confirm(`Delete "${name}"${details.split ? " and all its parts" : ""}? This can't be undone.`) && remove.mutate(id, { onSuccess: onClose })}
          >
            Delete
          </button>
        )}
      </div>
    </div>
  );
}
