import { Link, useSearchParams } from "wouter";
import { type ComponentProps, type FormEvent, useState } from "react";
import {
  type BankChoice,
  type BankConnection,
  type BankConnections,
  useAccounts,
  useAddBankConnection,
  useBankConnections,
  useBanks,
  useDeleteBankConnection,
  useSaveBankConnection,
  useSetUpBankAccounts,
  useSignInToBank,
  useToggleBankSync,
} from "./api";
import { formatDate, formatMoney, formatTime, today } from "./format";
import { Card, Drawer, ErrorMessage, Field, Message } from "./ui";

type BankAccount = BankConnection["accounts"][number];

const PRIMARY = "button-bg-primary h-11 rounded-full px-4 font-medium text-inverse text-sm focus-ring disabled:opacity-50";

const RESULTS: Record<string, string> = {
  denied: "The bank sign-in was cancelled or refused. Nothing changed.",
  failed: "The bank sign-in didn't work. Try again. The server's log says why.",
};

export function BankSettings() {
  const { data, error, refetch } = useBankConnections();
  const [params] = useSearchParams();
  const [adding, setAdding] = useState(false);
  const result = params.get("result") ?? "";

  if (error && !data) return <ErrorMessage error={error} onRetry={refetch} />;
  if (!data) return <Message>Loading…</Message>;

  // Its application is used for the next bank too.
  const connected = data.connections.find(({ status }) => status !== "not_connected");

  return (
    <>
      {RESULTS[result] && <ErrorMessage error={new Error(RESULTS[result])} />}
      {result === "connected" && <output className="block text-sm">Connected. Choose below what to do with the accounts at the bank.</output>}
      {data.connections.length === 0 && (
        <Card title="Connect your banks">
          <div className="space-y-4">
            <Steps callbackUrl={data.callback_url} />
            <ApplicationForm data={data} />
          </div>
        </Card>
      )}
      {data.connections.map((connection) => (
        <Connection key={connection.id} connection={connection} data={data} />
      ))}
      {connected && (
        <button type="button" className={PRIMARY} onClick={() => setAdding(true)}>
          Connect another bank
        </button>
      )}
      {connected && adding && <BankPicker connection={connected} data={data} onClose={() => setAdding(false)} />}
    </>
  );
}

function Steps({ callbackUrl }: { callbackUrl: string }) {
  return (
    <ol className="list-decimal space-y-1 pl-5 text-secondary text-sm">
      <li>
        Register an application at{" "}
        <a href="https://enablebanking.com" target="_blank" rel="noreferrer" className="underline">
          Enable Banking
        </a>
        , with the redirect URL <code className="break-all text-primary">{callbackUrl}</code>
      </li>
      <li>Enter its id and private key here, and save.</li>
      <li>Choose your bank and sign in to it.</li>
    </ol>
  );
}

// Adds the first connection, or changes one that has no bank yet.
function ApplicationForm({ data, connection }: { data: BankConnections; connection?: BankConnection }) {
  const add = useAddBankConnection();
  const save = useSaveBankConnection(connection?.id ?? "");
  const error = add.error ?? save.error;

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget;
    const values = new FormData(form);
    const [country, application_id, private_key] = ["country", "application_id", "private_key"].map((name) => String(values.get(name)).trim()) as [
      string,
      string,
      string,
    ];
    if (!connection) return add.mutate({ country, application_id, private_key });
    save.mutate({ country, ...(application_id && { application_id }), ...(private_key && { private_key }) }, { onSuccess: () => form.reset() });
  };

  return (
    <form className="space-y-4" onSubmit={submit}>
      {error && <ErrorMessage error={error} />}
      {save.isSuccess && <output className="block text-sm">Saved.</output>}
      <Field label="Country">
        <CountrySelect name="country" required defaultValue={connection?.country ?? ""} countries={data.countries} />
      </Field>
      <Field label={connection ? "Application id (saved; enter another to replace it)" : "Application id"}>
        <input name="application_id" className="control w-full" required={!connection} autoComplete="off" />
      </Field>
      <Field label={connection ? "Private key (saved; paste another to replace it)" : "Private key"}>
        <textarea
          name="private_key"
          rows={5}
          className="control h-auto w-full py-2 font-mono text-xs"
          required={!connection}
          autoComplete="off"
          spellCheck={false}
          placeholder={"-----BEGIN PRIVATE KEY-----\n…"}
        />
      </Field>
      <button type="submit" className="control disabled:opacity-50" disabled={add.isPending || save.isPending}>
        Save
      </button>
    </form>
  );
}

function CountrySelect({ countries, ...props }: { countries: BankConnections["countries"] } & ComponentProps<"select">) {
  return (
    <select {...props} className="control w-full">
      <option value="" disabled>
        Choose a country
      </option>
      {countries.map(({ value, label }) => (
        <option key={value} value={value}>
          {label}
        </option>
      ))}
    </select>
  );
}

function statusText({ status, access_until, syncing }: BankConnection) {
  if (syncing) return "Syncing…";
  if (status === "not_connected") return "No bank connected yet";
  if (status === "expired") return "Access has ended. Sign in to the bank again to keep syncing.";
  if (status === "needs_renewal") return "The bank refuses access. Sign in to it again to keep syncing.";
  return access_until ? `Connected until ${formatDate(access_until.slice(0, 10), "medium")}` : "Connected";
}

function Connection({ connection, data }: { connection: BankConnection; data: BankConnections }) {
  const { id, bank, status, syncing, last_synced_at, imported, problems, rate_limited, accounts } = connection;
  const [choosing, setChoosing] = useState(false);
  const sync = useToggleBankSync(id);
  const signIn = useSignInToBank(id);
  const save = useSaveBankConnection(id);
  const remove = useDeleteBankConnection(id);

  const error = sync.error ?? signIn.error ?? save.error ?? remove.error;
  const name = bank ?? "Your Enable Banking application";
  const needsSignIn = status === "expired" || status === "needs_renewal";
  const linked = accounts.filter(({ account }) => account);
  const waiting = accounts.filter(({ account, ignored }) => !account && !ignored);
  const ignored = accounts.filter((account) => !account.account && account.ignored);

  return (
    <Card title={name}>
      <div className="space-y-4 text-sm">
        {error && <ErrorMessage error={error} />}
        <div>
          <p className={needsSignIn ? "text-destructive" : "text-secondary"}>{statusText(connection)}</p>
          {last_synced_at && (
            <p className="text-secondary text-xs">
              Last synced {formatTime(last_synced_at)}
              {imported !== null && `, ${imported} new ${imported === 1 ? "transaction" : "transactions"}`}
            </p>
          )}
        </div>
        {!syncing && (rate_limited || problems.length > 0) && (
          <div className="rounded-2xl border border-secondary p-3">
            <p className="font-medium">The latest sync had problems</p>
            <ul className="list-disc space-y-1 pl-5 text-secondary">
              {rate_limited && <li>The bank allows no more requests for now. The next sync tries again.</li>}
              {problems.map((problem) => (
                <li key={problem} className="break-words">
                  {problem}
                </li>
              ))}
            </ul>
          </div>
        )}

        <div className="flex flex-wrap gap-2">
          {status === "not_connected" ? (
            <button type="button" className={PRIMARY} onClick={() => setChoosing(true)}>
              Choose a bank
            </button>
          ) : (
            <>
              <button
                type="button"
                className={needsSignIn ? PRIMARY : "control disabled:opacity-50"}
                disabled={signIn.isPending || signIn.isSuccess}
                onClick={() => signIn.mutate({})}
              >
                {needsSignIn ? "Sign in to the bank" : "Renew access"}
              </button>
              {!needsSignIn && (
                <button type="button" className="control disabled:opacity-50" disabled={sync.isPending} onClick={() => sync.mutate(!syncing)}>
                  {syncing ? "Stop syncing" : "Sync now"}
                </button>
              )}
            </>
          )}
          <button
            type="button"
            className="control text-destructive disabled:opacity-50"
            disabled={remove.isPending}
            onClick={() =>
              window.confirm(`Remove ${name}? Its accounts and transactions stay, but no longer sync. To connect again you may need the private key.`) &&
              remove.mutate()
            }
          >
            Remove
          </button>
        </div>

        {waiting.length > 0 && <SetUpForm connection={connection} accounts={waiting} data={data} />}

        {linked.length > 0 && (
          <ul className="divide-y divide-subdued">
            {linked.map((bankAccount) => (
              <li key={bankAccount.id} className="py-2">
                <Link href={`/accounts/${bankAccount.account?.id}`} className="hover:underline">
                  {bankAccount.account?.name}
                </Link>
                <span className="block text-secondary text-xs">{accountLabel(bankAccount)}</span>
              </li>
            ))}
          </ul>
        )}
        {status === "connected" && accounts.length === 0 && !syncing && <p className="text-secondary">The bank gave access to no accounts.</p>}
        {ignored.length > 0 && (
          <details>
            <summary className="cursor-pointer text-secondary">Left out ({ignored.length})</summary>
            <div className="pt-2">
              <SetUpForm connection={connection} accounts={ignored} data={data} />
            </div>
          </details>
        )}

        {status === "not_connected" ? (
          <details>
            <summary className="cursor-pointer text-secondary">Change the application</summary>
            <div className="space-y-4 pt-2">
              <Steps callbackUrl={data.callback_url} />
              <ApplicationForm data={data} connection={connection} />
            </div>
          </details>
        ) : (
          <Field label="Sync, besides once a day. Banks limit how often, usually to four times a day.">
            <select
              className="control w-full"
              value={connection.sync_interval_minutes ?? ""}
              disabled={save.isPending}
              onChange={({ target }) => save.mutate({ sync_interval_minutes: target.value ? Number(target.value) : null })}
            >
              <option value="">Only the daily sync</option>
              {data.sync_intervals.map((minutes) => (
                <option key={minutes} value={minutes}>
                  {minutes < 60 ? `Every ${minutes} minutes` : minutes === 60 ? "Every hour" : `Every ${minutes / 60} hours`}
                </option>
              ))}
            </select>
          </Field>
        )}
      </div>
      {choosing && <BankPicker connection={connection} data={data} onClose={() => setChoosing(false)} />}
    </Card>
  );
}

const accountLabel = ({ name, iban_end, currency }: BankAccount) => [name, iban_end && `…${iban_end}`, currency].filter(Boolean).join(" · ");

function BankPicker({ connection, data, onClose }: { connection: BankConnection; data: BankConnections; onClose: () => void }) {
  const [country, setCountry] = useState(connection.country);
  const [search, setSearch] = useState("");
  const banks = useBanks(connection.id, country);
  const signIn = useSignInToBank(connection.id);
  const wanted = search.trim().toLowerCase();
  const found = banks.data?.filter(({ name, bic }) => `${name} ${bic ?? ""}`.toLowerCase().includes(wanted));
  const leaving = signIn.isPending || signIn.isSuccess;

  return (
    <Drawer title="Choose your bank" onClose={onClose}>
      {signIn.error && <ErrorMessage error={signIn.error} />}
      <Field label="Country">
        <CountrySelect value={country} countries={data.countries} onChange={({ target }) => setCountry(target.value)} />
      </Field>
      <Field label="Search">
        <input type="search" className="control w-full" value={search} onChange={({ target }) => setSearch(target.value)} />
      </Field>
      {leaving && <output className="block text-sm">Opening the bank's page…</output>}
      {banks.error && <ErrorMessage error={banks.error} onRetry={banks.refetch} />}
      {banks.isLoading && <Message>Loading…</Message>}
      {found?.length === 0 && <Message>No bank found.</Message>}
      <ul className="-mx-2">
        {found?.map(({ name, logo_url, beta }) => (
          <li key={name}>
            <button
              type="button"
              className="flex w-full items-center gap-3 rounded-2xl px-2 py-2 text-left text-sm hover:bg-surface-hover focus-ring disabled:opacity-50"
              disabled={leaving}
              onClick={() => signIn.mutate({ bank: name, country })}
            >
              {logo_url ? (
                <img src={logo_url} alt="" loading="lazy" className="size-8 shrink-0 rounded bg-white object-contain" />
              ) : (
                <span aria-hidden className="size-8 shrink-0 rounded bg-surface-inset" />
              )}
              {name}
              {beta && <span className="text-secondary text-xs">Beta</span>}
            </button>
          </li>
        ))}
      </ul>
    </Drawer>
  );
}

function SetUpForm({ connection, accounts, data }: { connection: BankConnection; accounts: BankAccount[]; data: BankConnections }) {
  const setUp = useSetUpBankAccounts(connection.id);
  const existing = useAccounts().data?.filter(({ linked, type }) => !linked && (type === "depository" || type === "credit_card"));

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const values = new FormData(event.currentTarget);
    setUp.mutate({
      sync_start_date: String(values.get("sync_start_date")) || null,
      accounts: accounts.map(({ id }): BankChoice => {
        const [action, target] = String(values.get(`choice-${id}`)).split(":");
        if (action === "link") return { id, action, account_id: target };
        if (action === "create") return { id, action, type: target as BankChoice["type"], subtype: (values.get(`subtype-${id}`) as string) || null };
        return { id, action: "ignore" };
      }),
    });
  };

  return (
    <form className="space-y-4 rounded-2xl border border-secondary p-3" onSubmit={submit}>
      <p className="font-medium">What should happen with these accounts?</p>
      {setUp.error && <ErrorMessage error={setUp.error} />}
      {accounts.map((account) => (
        <AccountChoice key={account.id} account={account} types={data.account_types} existing={existing ?? []} />
      ))}
      <Field label="Only fetch transactions from this date on. Leave it empty for all the bank gives.">
        <input type="date" name="sync_start_date" className="control w-full" max={today()} defaultValue={connection.sync_start_date ?? ""} />
      </Field>
      <button type="submit" className={PRIMARY} disabled={setUp.isPending}>
        Save and sync
      </button>
    </form>
  );
}

function AccountChoice({
  account,
  types,
  existing,
}: { account: BankAccount; types: BankConnections["account_types"]; existing: { id: string; name: string; currency: string }[] }) {
  const { id, ignored, suggested_type, suggested_subtype, balance, currency } = account;
  const [choice, setChoice] = useState(ignored || !suggested_type ? "ignore" : `create:${suggested_type}`);
  const type = types.find((candidate) => choice === `create:${candidate.id}`);

  return (
    <div className="space-y-2">
      <Field label={[accountLabel(account), balance && formatMoney(Number(balance), currency)].filter(Boolean).join(" · ")}>
        <select name={`choice-${id}`} className="control w-full" value={choice} onChange={({ target }) => setChoice(target.value)}>
          <optgroup label="Add as a new account">
            {types.map(({ id: key, name }) => (
              <option key={key} value={`create:${key}`}>
                New: {key === "depository" ? "Bank account" : name}
              </option>
            ))}
          </optgroup>
          {existing.length > 0 && (
            <optgroup label="Link to an account you have">
              {existing.map((candidate) => (
                <option key={candidate.id} value={`link:${candidate.id}`}>
                  {candidate.name} ({candidate.currency})
                </option>
              ))}
            </optgroup>
          )}
          <option value="ignore">Leave it out</option>
        </select>
      </Field>
      {type && type.subtypes.length > 1 && (
        <Field label="Type">
          <select
            key={type.id}
            name={`subtype-${id}`}
            className="control w-full"
            defaultValue={type.id === suggested_type ? (suggested_subtype ?? "") : ""}
          >
            <option value="">None</option>
            {type.subtypes.map((subtype) => (
              <option key={subtype.id} value={subtype.id}>
                {subtype.name}
              </option>
            ))}
          </select>
        </Field>
      )}
    </div>
  );
}
