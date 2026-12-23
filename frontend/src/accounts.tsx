import { Link } from "wouter";
import { type Account, useAccounts, useMe, useSync, useToggleSync } from "./api";
import { formatMoney, formatTime } from "./format";
import { Card, ErrorMessage, LetterTile, Message } from "./ui";

export function AccountsPage() {
  const { data, error, refetch } = useAccounts(true);
  const role = useMe().data?.role;
  const isAdmin = role === "admin" || role === "super_admin";
  const active = data?.filter((account) => account.active) ?? [];
  const groups = [
    { title: "Money you have", accounts: active.filter(({ classification }) => classification === "asset") },
    { title: "Money you owe", accounts: active.filter(({ classification }) => classification === "liability") },
    { title: "Turned off", accounts: data?.filter((account) => !account.active) ?? [] },
  ];

  return (
    <div className="space-y-4">
      <title>Accounts | visst</title>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="font-semibold text-3xl tracking-tight lg:text-4xl">Accounts</h1>
        <SyncAll />
      </div>
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data?.length === 0 && (
        <Message>
          No accounts yet.{" "}
          {isAdmin && (
            <Link href="/settings/banks" className="underline">
              Connect your bank
            </Link>
          )}
        </Message>
      )}
      {groups.map(
        ({ title, accounts }) =>
          accounts.length > 0 && (
            <Card key={title} title={title}>
              <ul className="-mx-2">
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

function SyncAll() {
  const sync = useSync().data;
  const toggle = useToggleSync();
  if (!sync) return null;

  return (
    <div className="flex items-center gap-3">
      <output className="text-secondary text-xs">
        {toggle.error ? toggle.error.message : sync.syncing ? "Syncing…" : sync.last_synced_at && `Synced ${formatTime(sync.last_synced_at)}`}
      </output>
      <button type="button" className="control disabled:opacity-50" disabled={toggle.isPending} onClick={() => toggle.mutate(!sync.syncing)}>
        {sync.syncing ? "Stop" : "Sync"}
      </button>
    </div>
  );
}

function AccountRow({ account: { id, name, type_label, institution_name, balance, currency, active } }: { account: Account }) {
  return (
    <li>
      <Link
        href={`/accounts/${id}`}
        className={`flex items-center gap-4 rounded-2xl px-2 py-3 text-sm hover:bg-surface-hover focus-ring ${active ? "" : "opacity-60"}`}
      >
        <LetterTile name={name} />
        <span className="min-w-0 flex-1">
          <span className="block truncate font-medium">{name}</span>
          <span className="block truncate text-secondary text-xs">{[type_label, institution_name].filter(Boolean).join(" · ")}</span>
        </span>
        <span className="privacy-sensitive font-medium tabular-nums">{formatMoney(Number(balance), currency)}</span>
      </Link>
    </li>
  );
}
