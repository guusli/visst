import { type FormEvent, useState } from "react";
import { type TransactionDetails, useTransfer, useTransferCandidates } from "./api";
import { formatMoney } from "./format";
import { ErrorMessage, Field, Message } from "./ui";
import { TransactionButton } from "./transaction-button";

// The other side of a transfer, or a suggestion to look at.
export function Transfer({
  transaction: { id },
  details: { transfer, transfer_hint },
  onLink,
  onOpen,
}: TransactionDetails & { onLink: () => void; onOpen: (id: string) => void }) {
  const change = useTransfer(id);
  if (!transfer && !transfer_hint) return null;

  const other = transfer?.other;
  const suggested = !transfer || transfer.suggested;
  const unlink = () => {
    const consequence = transfer?.has_fees ? "The transfer's fees are deleted" : "Both count as income and spending again";
    if (suggested || window.confirm(`Unlink the two? ${consequence}. Both transactions stay.`)) change.mutate(null);
  };

  return (
    <section className="space-y-2 rounded-2xl border border-secondary p-3 text-sm">
      <h3 className="font-medium">{suggested ? "Is this a transfer between your accounts?" : "Transfer"}</h3>
      {change.error && <ErrorMessage error={change.error} />}
      {other && <TransactionButton transaction={other} onClick={() => onOpen(other.id)} />}
      {transfer && !other && <p className="text-secondary">The other side is on an account that isn't shared with you.</p>}
      {!transfer && <p className="text-secondary">Another account has a transaction that looks like the other side.</p>}
      <div className="flex gap-2 empty:hidden">
        {(!transfer || transfer.can_unlink) && (
          <button type="button" className="control flex-1 disabled:opacity-50" disabled={change.isPending} onClick={unlink}>
            {suggested ? "Not a transfer" : "Unlink"}
          </button>
        )}
        {!transfer && (
          <button type="button" className="control flex-1" onClick={onLink}>
            Show matches
          </button>
        )}
        {transfer?.can_confirm && other && (
          <button
            type="button"
            className="button-bg-primary h-11 flex-1 rounded-full font-medium text-inverse text-sm focus-ring disabled:opacity-50"
            disabled={change.isPending}
            onClick={() => change.mutate({ transaction_id: other.id })}
          >
            Yes, link them
          </button>
        )}
      </div>
    </section>
  );
}

export function TransferForm({ transaction, onDone }: TransactionDetails & { onDone: () => void }) {
  const { data, error, refetch } = useTransferCandidates(transaction.id);
  const link = useTransfer(transaction.id);
  const [accountId, setAccountId] = useState("");
  const incoming = transaction.amount.startsWith("-");

  const addOtherSide = (event: FormEvent) => {
    event.preventDefault();
    link.mutate({ account_id: accountId }, { onSuccess: onDone });
  };

  return (
    <div className="space-y-6 text-sm">
      <div>
        <p className="privacy-sensitive font-medium text-2xl">{formatMoney(-Number(transaction.amount), transaction.currency)}</p>
        <p className="text-secondary">
          {transaction.name} · {transaction.account.name}
        </p>
      </div>
      {link.error && <ErrorMessage error={link.error} />}
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && (
        <>
          <section className="space-y-2">
            <h3 className="font-medium">Which is the other side?</h3>
            {data.transactions.length === 0 && (
              <p className="text-secondary">No transaction of the opposite amount within 30 days on your other accounts.</p>
            )}
            <ul>
              {data.transactions.map((candidate) => (
                <li key={candidate.id}>
                  <TransactionButton
                    transaction={candidate}
                    disabled={link.isPending}
                    onClick={() => link.mutate({ transaction_id: candidate.id }, { onSuccess: onDone })}
                  />
                </li>
              ))}
            </ul>
          </section>
          {data.accounts.length > 0 && (
            <form className="space-y-2 border-secondary border-t pt-4" onSubmit={addOtherSide}>
              <h3 className="font-medium">Not there?</h3>
              <p className="text-secondary">Add it to an account whose bank won't report it, such as one you update by hand.</p>
              <Field label={incoming ? "From account" : "To account"}>
                <select className="control w-full" required value={accountId} onChange={({ target }) => setAccountId(target.value)}>
                  <option value="">Choose an account</option>
                  {data.accounts.map(({ id, name }) => (
                    <option key={id} value={id}>
                      {name}
                    </option>
                  ))}
                </select>
              </Field>
              <button type="submit" className="control w-full disabled:opacity-50" disabled={link.isPending}>
                Add the other side
              </button>
            </form>
          )}
        </>
      )}
      <button type="button" className="control w-full" onClick={onDone}>
        Cancel
      </button>
    </div>
  );
}
