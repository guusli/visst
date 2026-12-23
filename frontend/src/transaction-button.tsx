import type { Transaction } from "./api";
import { formatDate, formatMoney } from "./format";

// Another transaction, to open or to pick.
export function TransactionButton({
  transaction: { name, date, account, amount, currency },
  disabled,
  onClick,
}: { transaction: Transaction; disabled?: boolean; onClick: () => void }) {
  return (
    <button
      type="button"
      className="flex w-full items-center gap-4 rounded-2xl px-2 py-1.5 text-left hover:bg-surface-hover focus-ring disabled:opacity-50"
      disabled={disabled}
      onClick={onClick}
    >
      <span className="min-w-0 flex-1">
        <span className="block truncate">{name}</span>
        <span className="block truncate text-secondary text-xs">
          {account.name} · {formatDate(date, "medium")}
        </span>
      </span>
      <span className="privacy-sensitive tabular-nums">{formatMoney(-Number(amount), currency)}</span>
    </button>
  );
}
