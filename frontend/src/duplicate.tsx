import { type TransactionDetails, useDuplicate, useDuplicateCandidates } from "./api";
import { formatMoney } from "./format";
import { TransactionButton } from "./transaction-button";
import { ErrorMessage, Message } from "./ui";

const confirmMerge = ({ split }: TransactionDetails["details"]) =>
  window.confirm(
    `Merge the two? The pending one${split ? " and its parts are" : " is"} deleted. The booked one keeps its name and gets the pending one's date, category, notes, tags and attachments. This can't be undone.`,
  );

export function Duplicate({ transaction: { id }, details, onOpen }: TransactionDetails & { onOpen: (id: string) => void }) {
  const change = useDuplicate(id);
  const booked = details.possible_duplicate;
  if (!booked) return null;

  return (
    <section className="space-y-2 rounded-2xl border border-secondary p-3 text-sm">
      <h3 className="font-medium">Is this the same as this booked transaction?</h3>
      {change.error && <ErrorMessage error={change.error} />}
      <TransactionButton transaction={booked} onClick={() => onOpen(booked.id)} />
      <div className="flex gap-2">
        <button type="button" className="control flex-1 disabled:opacity-50" disabled={change.isPending} onClick={() => change.mutate(null)}>
          No, keep both
        </button>
        <button
          type="button"
          className="button-bg-primary h-11 flex-1 rounded-full font-medium text-inverse text-sm focus-ring disabled:opacity-50"
          disabled={change.isPending}
          onClick={() => confirmMerge(details) && change.mutate(booked.id, { onSuccess: () => onOpen(booked.id) })}
        >
          Yes, merge
        </button>
      </div>
    </section>
  );
}

export function MergeForm({
  transaction,
  details,
  onCancel,
  onMerged,
}: TransactionDetails & { onCancel: () => void; onMerged: (id: string) => void }) {
  const { data, error, refetch } = useDuplicateCandidates(transaction.id);
  const merge = useDuplicate(transaction.id);

  return (
    <div className="space-y-4 text-sm">
      <div>
        <p className="privacy-sensitive font-medium text-2xl">{formatMoney(-Number(transaction.amount), transaction.currency)}</p>
        <p className="text-secondary">{transaction.name}</p>
      </div>
      <h3 className="font-medium">Which booked transaction is it?</h3>
      {merge.error && <ErrorMessage error={merge.error} />}
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data?.length === 0 && <p className="text-secondary">There are no booked transactions on this account.</p>}
      <ul>
        {data?.map((booked) => (
          <li key={booked.id}>
            <TransactionButton
              transaction={booked}
              disabled={merge.isPending}
              onClick={() => confirmMerge(details) && merge.mutate(booked.id, { onSuccess: () => onMerged(booked.id) })}
            />
          </li>
        ))}
      </ul>
      <button type="button" className="control w-full" onClick={onCancel}>
        Cancel
      </button>
    </div>
  );
}
