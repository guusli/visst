import { Link } from "wouter";
import { type Account, useAccounts } from "./api";
import { formatMoney } from "./format";
import { Card, ErrorMessage, Message } from "./ui";

export function AccountsPage() {
  const { data, error, refetch } = useAccounts(true);
  const active = data?.filter((account) => account.active) ?? [];
  const groups = [
    { title: "Money you have", accounts: active.filter(({ classification }) => classification === "asset") },
    { title: "Money you owe", accounts: active.filter(({ classification }) => classification === "liability") },
    { title: "Turned off", accounts: data?.filter((account) => !account.active) ?? [] },
  ];

  return (
    <div className="space-y-4">
      <title>Accounts | visst</title>
      <h1 className="font-medium text-xl lg:text-3xl">Accounts</h1>
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data?.length === 0 && <Message>No accounts yet. Connect your bank in the full app.</Message>}
      {groups.map(
        ({ title, accounts }) =>
          accounts.length > 0 && (
            <Card key={title} title={title}>
              <ul className="-mx-2 divide-y divide-subdued">
                {accounts.map((account) => (
                  <AccountRow key={account.id} account={account} />
                ))}
              </ul>
            </Card>
          ),
      )}
    </div>
  );
}

function AccountRow({ account: { id, name, type_label, institution_name, balance, currency, active } }: { account: Account }) {
  return (
    <li>
      <Link
        href={`/accounts/${id}`}
        className={`flex items-center gap-4 rounded-lg px-2 py-3 text-sm hover:bg-surface-hover focus-ring ${active ? "" : "opacity-60"}`}
      >
        <span className="min-w-0 flex-1">
          <span className="block truncate font-medium">{name}</span>
          <span className="block truncate text-secondary text-xs">{[type_label, institution_name].filter(Boolean).join(" · ")}</span>
        </span>
        <span className="privacy-sensitive font-medium tabular-nums">{formatMoney(Number(balance), currency)}</span>
      </Link>
    </li>
  );
}
