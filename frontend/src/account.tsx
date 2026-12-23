import { ChevronDown } from "lucide-react";
import { type FormEvent, useState } from "react";
import { Link, useLocation } from "wouter";
import {
  type AccountDetails,
  type BalanceUpdate,
  type SharePermission,
  useAccount,
  useBalanceUpdates,
  useBalances,
  useDeleteAccount,
  useDeleteBalanceUpdate,
  useSaveBalanceUpdate,
  useShareAccount,
  useSharing,
  useSyncAccount,
  useUnlinkAccount,
  useUpdateAccount,
} from "./api";
import { BalanceChart } from "./balance-chart";
import { amountInput, formatDate, formatMoney, formatTime, today } from "./format";
import { Transactions } from "./transactions";
import { BigMoney, Card, Drawer, ErrorMessage, Field, Message, Pages, PeriodSelect, SavedInput, SavedNotes, Toggle, usePeriod } from "./ui";

export function AccountPage({ id }: { id: string }) {
  const { data, error, refetch } = useAccount(id);
  const [panel, setPanel] = useState<"edit" | "sharing">();
  const sync = useSyncAccount(id);

  return (
    <div className="space-y-4">
      <title>{`${data?.account.name ?? "Account"} | visst`}</title>
      <Link href="/accounts" className="text-secondary text-sm hover:underline">
        ← Accounts
      </Link>
      {error && !data && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <div className="mr-auto min-w-0 max-sm:w-full">
              <h1 className="truncate font-semibold text-3xl tracking-tight lg:text-4xl">{data.account.name}</h1>
              <p className="text-secondary text-sm">
                {[data.account.type_label, data.account.institution_name, !data.account.active && "Turned off"].filter(Boolean).join(" · ")}
              </p>
            </div>
            {data.details.bank && !data.details.bank.needs_authorization && (
              <button type="button" className="control disabled:opacity-50" disabled={data.details.syncing || sync.isPending} onClick={() => sync.mutate()}>
                Sync
              </button>
            )}
            {data.details.owned && (
              <button type="button" className="control" onClick={() => setPanel("sharing")}>
                Sharing
              </button>
            )}
            {(data.details.can_edit || data.details.include_in_finances !== null) && (
              <button type="button" className="control" onClick={() => setPanel("edit")}>
                Edit
              </button>
            )}
          </div>

          {sync.error && <ErrorMessage error={sync.error} />}
          <Balance {...data} />
          <BalanceUpdates {...data} />
          <h2 className="pt-2 font-medium text-lg">Transactions</h2>
          {data.account.active ? <Transactions accountId={id} /> : <Message>Turn the account on to see its transactions.</Message>}

          {panel === "edit" && <EditDrawer {...data} onClose={() => setPanel(undefined)} />}
          {panel === "sharing" && <SharingDrawer accountId={id} onClose={() => setPanel(undefined)} />}
        </>
      )}
    </div>
  );
}

function syncText({ syncing, bank }: AccountDetails["details"]) {
  if (syncing) return "Updating balances…";
  if (bank?.needs_authorization) return "No longer syncing. An admin has to sign in to the bank again, under Settings, Banks.";
  return bank?.last_synced_at && `Synced with the bank ${formatTime(bank.last_synced_at)}`;
}

function Balance({ account, details }: AccountDetails) {
  const { data, error, refetch, isPlaceholderData } = useBalances(account.id, usePeriod());

  return (
    <Card highlighted>
      <div className="mb-4 flex items-start justify-between gap-4">
        <div>
          <p className="text-secondary text-sm">{account.classification === "asset" ? "Balance" : "Owed"}</p>
          <p className="text-4xl">
            <BigMoney amount={Number(account.balance)} currency={account.currency} />
          </p>
          <output className="text-secondary text-xs">{syncText(details)}</output>
        </div>
        <PeriodSelect />
      </div>
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      <div className={isPlaceholderData ? "opacity-60" : ""}>
        {data && data.balances.length > 0 && <BalanceChart balances={data.balances} currency={data.currency} />}
        {data?.balances.length === 0 && <Message>No balances in this period.</Message>}
      </div>
    </Card>
  );
}

function BalanceUpdates({ account, details }: AccountDetails) {
  const [page, setPage] = useState(1);
  const [editing, setEditing] = useState<BalanceUpdate | "new">();
  const { data, error, refetch } = useBalanceUpdates(account.id, page);
  const canAdd = details.can_edit && !account.linked;

  if (!canAdd && data?.balance_updates.length === 0) return null;

  return (
    <Card>
      {/* A synced account gets one almost every day, so the list starts closed. */}
      <details className="group">
        <summary className="flex cursor-pointer list-none items-center justify-between rounded-2xl font-medium text-lg focus-ring">
          Balance updates
          <ChevronDown size={18} className="text-secondary group-open:rotate-180" aria-hidden="true" />
        </summary>
        <div className="space-y-3 pt-3">
          <p className="text-secondary text-sm">
            {account.linked ? "Balances the bank reported." : "What the account held on a date. Days in between follow from the transactions."}
          </p>
          {error && <ErrorMessage error={error} onRetry={refetch} />}
          {canAdd && (
            <button type="button" className="control" onClick={() => setEditing("new")}>
              Set balance
            </button>
          )}
          <ul className="divide-y divide-subdued">
            {data?.balance_updates.map((update) => (
              <li key={update.id} className="flex items-center gap-4 py-2 text-sm">
                <span className="min-w-0 flex-1">
                  {formatDate(update.date, "medium")}
                  {update.opening && <span className="text-secondary"> · Opening balance</span>}
                  {update.notes && <span className="block truncate text-secondary text-xs">{update.notes}</span>}
                </span>
                <span className="privacy-sensitive tabular-nums">{formatMoney(Number(update.amount), update.currency)}</span>
                {details.can_edit && (
                  <button
                    type="button"
                    className="text-secondary underline"
                    aria-label={`Edit balance on ${formatDate(update.date, "medium")}`}
                    onClick={() => setEditing(update)}
                  >
                    Edit
                  </button>
                )}
              </li>
            ))}
          </ul>
          {data && <Pages {...data.pagination} noun="balance updates" onChange={setPage} />}
        </div>
      </details>
      {editing && (
        <BalanceUpdateDrawer
          accountId={account.id}
          currency={account.currency}
          update={editing === "new" ? undefined : editing}
          onClose={() => setEditing(undefined)}
        />
      )}
    </Card>
  );
}

function BalanceUpdateDrawer({
  accountId,
  currency,
  update,
  onClose,
}: { accountId: string; currency: string; update?: BalanceUpdate; onClose: () => void }) {
  const save = useSaveBalanceUpdate(accountId);
  const remove = useDeleteBalanceUpdate();
  const error = save.error ?? remove.error;

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    save.mutate({ id: update?.id, date: String(form.get("date")), amount: String(form.get("amount")) }, { onSuccess: onClose });
  };

  return (
    <Drawer title={update ? "Edit balance" : "Set balance"} onClose={onClose}>
      <form className="space-y-4" onSubmit={submit}>
        {error && <ErrorMessage error={error} />}
        <Field label="Date">
          <input type="date" name="date" required max={today()} defaultValue={update?.date ?? today()} className="control w-full" />
        </Field>
        <Field label={`Balance (${currency})`}>
          <input
            type="number"
            name="amount"
            required
            step="any"
            defaultValue={update && amountInput(update.amount)}
            className="control w-full"
          />
        </Field>
        <p className="text-secondary text-xs">A balance already set on that date is replaced.</p>
        <button
          type="submit"
          className="button-bg-primary h-11 w-full rounded-full font-medium text-inverse text-sm focus-ring disabled:opacity-50"
          disabled={save.isPending}
        >
          Save
        </button>
        {update && !update.opening && (
          <button
            type="button"
            className="control w-full text-destructive disabled:opacity-50"
            disabled={remove.isPending}
            onClick={() =>
              window.confirm(`Delete the balance set on ${formatDate(update.date, "medium")}?`) &&
              remove.mutate(update.id, { onSuccess: onClose })
            }
          >
            Delete
          </button>
        )}
      </form>
    </Drawer>
  );
}

function EditDrawer({ account, details, onClose }: AccountDetails & { onClose: () => void }) {
  const [, navigate] = useLocation();
  const { mutate: save, error } = useUpdateAccount(account.id);
  const remove = useDeleteAccount(account.id);
  const unlink = useUnlinkAccount(account.id);
  const failed = error ?? remove.error ?? unlink.error;
  const locked = !details.can_edit;

  return (
    <Drawer title="Edit account" onClose={onClose}>
      {failed && <ErrorMessage error={failed} />}
      {details.include_in_finances !== null && (
        <Toggle
          label="Count in my totals"
          checked={details.include_in_finances}
          disabled={false}
          onChange={(include_in_finances) => save({ include_in_finances })}
        >
          Only changes what you see, not the owner.
        </Toggle>
      )}
      {!locked && (
        <>
          <Field label="Name">
            <SavedInput required value={account.name} onSave={(name) => save({ name })} />
          </Field>
          {!account.linked && (
            <Field label={`Balance today (${account.currency})`}>
              <SavedInput type="number" step="any" required value={amountInput(account.balance)} onSave={(balance) => save({ balance })} />
            </Field>
          )}
          {details.subtypes.length > 1 && (
            <Field label="Type">
              <select className="control w-full" value={account.subtype ?? ""} onChange={({ target }) => save({ subtype: target.value })}>
                <option value="">None</option>
                {details.subtypes.map((subtype) => (
                  <option key={subtype.id} value={subtype.id}>
                    {subtype.name}
                  </option>
                ))}
              </select>
            </Field>
          )}
          {account.type === "credit_card" && (
            <Field label={`Available credit (${account.currency})`}>
              <SavedInput
                type="number"
                min="0"
                step="any"
                value={details.available_credit ? amountInput(details.available_credit) : ""}
                onSave={(available_credit) => save({ available_credit: available_credit || null })}
              />
            </Field>
          )}
          <Field label="Bank">
            <SavedInput value={account.institution_name ?? ""} onSave={(institution_name) => save({ institution_name })} />
          </Field>
          <Field label="Bank's website, for the logo">
            <SavedInput value={details.institution_domain ?? ""} onSave={(institution_domain) => save({ institution_domain })} />
          </Field>
          <Field label="Notes">
            <SavedNotes value={details.notes} disabled={false} onSave={(notes) => save({ notes })} />
          </Field>
          <Toggle
            label="Leave out of reports"
            checked={details.exclude_from_reports}
            disabled={false}
            onChange={(exclude_from_reports) => save({ exclude_from_reports })}
          >
            Its transactions don't count on the dashboard.
          </Toggle>
          <Toggle label="Active" checked={account.active} disabled={false} onChange={(active) => save({ active })}>
            Turned off, it's hidden from the transaction list and all totals.
          </Toggle>
        </>
      )}
      <div className="flex items-center justify-between gap-4 border-secondary border-t pt-4 text-sm">
        <a href={`/accounts/${account.id}`} className="text-secondary underline">
          Logo and more in the full app
        </a>
        {details.can_edit && account.linked && (
          <button
            type="button"
            className="control shrink-0 disabled:opacity-50"
            disabled={unlink.isPending}
            onClick={() =>
              window.confirm(`Unlink "${account.name}" from its bank? Its transactions stay, but it no longer syncs.`) && unlink.mutate()
            }
          >
            Unlink from bank
          </button>
        )}
        {details.owned && !account.linked && (
          <button
            type="button"
            className="control shrink-0 text-destructive disabled:opacity-50"
            disabled={remove.isPending}
            onClick={() =>
              window.confirm(`Delete "${account.name}" and all its transactions? This can't be undone.`) &&
              remove.mutate(undefined, { onSuccess: () => navigate("/accounts") })
            }
          >
            Delete
          </button>
        )}
      </div>
    </Drawer>
  );
}

const PERMISSIONS: Record<SharePermission, string> = {
  read_only: "Can view",
  read_write: "Can categorize, tag and add notes",
  full_control: "Can change everything",
};

function SharingDrawer({ accountId, onClose }: { accountId: string; onClose: () => void }) {
  const { data, error, refetch } = useSharing(accountId);
  const share = useShareAccount(accountId);

  return (
    <Drawer title="Sharing" onClose={onClose}>
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {share.error && <ErrorMessage error={share.error} />}
      {data?.members.length === 0 && <p className="text-secondary text-sm">There's nobody else in the household. Invite them under Settings.</p>}
      {data?.members.map(({ id, name, permission }) => (
        <Field key={id} label={name}>
          <select
            className="control w-full"
            value={permission ?? ""}
            onChange={({ target }) => share.mutate({ user_id: id, permission: (target.value || null) as SharePermission | null })}
          >
            <option value="">Not shared</option>
            {Object.entries(PERMISSIONS).map(([key, label]) => (
              <option key={key} value={key}>
                {label}
              </option>
            ))}
          </select>
        </Field>
      ))}
    </Drawer>
  );
}
