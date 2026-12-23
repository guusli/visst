import { type FormEvent, useState } from "react";
import { type BulkChanges, useBulkDelete, useBulkUpdate, useCategories, useMerchants, useTags } from "./api";
import { Drawer, ErrorMessage, Field, MultiSelect, categoryLabel } from "./ui";

const transactionCount = (count: number) => `${count} ${count === 1 ? "transaction" : "transactions"}`;

// The API leaves out what this user may not change, so say when it did.
const result = (verb: string, changed: number, requested: number) =>
  changed === requested
    ? `${verb} ${transactionCount(changed)}.`
    : `${verb} ${changed} of ${transactionCount(requested)}. The rest can't be changed this way.`;

export function BulkBar({
  ids,
  onClear,
  onDone,
}: { ids: string[]; onClear: () => void; onDone: (message: string) => void }) {
  const [editing, setEditing] = useState(false);
  const remove = useBulkDelete();

  return (
    <>
      <div
        role="toolbar"
        aria-label="Selected transactions"
        className="fixed inset-x-4 bottom-4 z-30 max-sm:bottom-24 mx-auto flex max-w-lg flex-wrap items-center gap-2 rounded-3xl bg-container p-3 text-sm shadow-border-lg"
      >
        <span className="mr-auto font-medium">{ids.length} selected</span>
        <button type="button" className="control" onClick={() => setEditing(true)}>
          Edit
        </button>
        <button
          type="button"
          className="control text-destructive disabled:opacity-50"
          disabled={remove.isPending}
          onClick={() =>
            window.confirm(`Delete ${transactionCount(ids.length)}? This can't be undone.`) &&
            remove.mutate(ids, { onSuccess: ({ count }) => onDone(result("Deleted", count, ids.length)) })
          }
        >
          Delete
        </button>
        <button type="button" className="px-2 text-secondary underline" onClick={onClear}>
          Clear
        </button>
        {remove.error && <ErrorMessage error={remove.error} />}
      </div>
      {editing && (
        <BulkEditDrawer
          ids={ids}
          onClose={() => setEditing(false)}
          onSaved={(count) => onDone(result("Updated", count, ids.length))}
        />
      )}
    </>
  );
}

function BulkEditDrawer({ ids, onClose, onSaved }: { ids: string[]; onClose: () => void; onSaved: (count: number) => void }) {
  const categories = useCategories();
  const merchants = useMerchants();
  const tags = useTags();
  const [tagIds, setTagIds] = useState<string[]>([]);
  const update = useBulkUpdate();

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const filled = [...new FormData(event.currentTarget)].filter(([, value]) => typeof value === "string" && value.trim());
    const changes: Omit<BulkChanges, "transaction_ids"> = Object.fromEntries(filled);
    if (tagIds.length > 0) changes.tag_ids = tagIds;
    if (Object.keys(changes).length === 0) return onClose();
    update.mutate({ transaction_ids: ids, ...changes }, { onSuccess: ({ count }) => onSaved(count) });
  };

  return (
    <Drawer title={`Edit ${transactionCount(ids.length)}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={submit}>
        <p className="text-secondary text-sm">Only what you fill in changes.</p>
        {update.error && <ErrorMessage error={update.error} />}
        <Field label="Category">
          <select name="category_id" className="control w-full" defaultValue="">
            <option value="">No change</option>
            {categories.data?.map((category) => (
              <option key={category.id} value={category.id}>
                {categoryLabel(category)}
              </option>
            ))}
          </select>
        </Field>
        <Field label="Merchant">
          <select name="merchant_id" className="control w-full" defaultValue="">
            <option value="">No change</option>
            {merchants.data?.map((merchant) => (
              <option key={merchant.id} value={merchant.id}>
                {merchant.name}
              </option>
            ))}
          </select>
        </Field>
        <MultiSelect
          label="Replace tags"
          options={(tags.data ?? []).map((tag) => ({ value: tag.id, label: tag.name }))}
          selected={tagIds}
          onChange={setTagIds}
        />
        <Field label="Date">
          <input type="date" name="date" className="control w-full" />
        </Field>
        <Field label="Name">
          <input name="name" placeholder="No change" className="control w-full" />
        </Field>
        <Field label="Notes">
          <textarea name="notes" rows={3} placeholder="No change" className="control h-auto w-full py-2" />
        </Field>
        <button type="submit" className="button-bg-primary h-11 w-full rounded-full font-medium text-inverse text-sm focus-ring disabled:opacity-50" disabled={update.isPending}>
          Save
        </button>
      </form>
    </Drawer>
  );
}
