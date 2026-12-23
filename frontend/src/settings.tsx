import { Link, Redirect } from "wouter";
import { type FormEvent, type ReactNode, useState } from "react";
import {
  type PeriodKey,
  useAddPasskey,
  useDeleteMe,
  useDeletePasskey,
  useMe,
  usePasskeys,
  useSaveMe,
  useSavePassword,
  useSavePicture,
  useSignOut,
} from "./api";
import { LabelSettings } from "./labels";
import { BankSettings } from "./settings-banks";
import { HouseholdSettings } from "./settings-household";
import { ServerSettingsPage } from "./settings-server";
import { formatDate } from "./format";
import { Card, ErrorMessage, Field, Message, PERIODS, SavedInput, Toggle, pill } from "./ui";

const LABEL_PAGES = {
  categories: () => <LabelSettings kind="categories" />,
  tags: () => <LabelSettings kind="tags" />,
  merchants: () => <LabelSettings kind="merchants" />,
};

export function SettingsPage({ section }: { section?: string }) {
  const me = useMe();
  if (me.error) return <ErrorMessage error={me.error} onRetry={me.refetch} />;
  if (!me.data) return <Message>Loading…</Message>;

  const isAdmin = me.data.role === "admin" || me.data.role === "super_admin";
  const pages: Record<string, () => ReactNode> = {
    profile: ProfileSettings,
    household: HouseholdSettings,
    ...LABEL_PAGES,
    ...(isAdmin && { banks: BankSettings }),
    ...(me.data.manages_server && { server: ServerSettingsPage }),
  };
  const Page = pages[section ?? "profile"];
  if (!Page) return <Redirect to="/settings" replace />;

  return (
    <div className="mx-auto max-w-2xl space-y-4">
      <title>Settings | visst</title>
      <h1 className="font-semibold text-3xl tracking-tight lg:text-4xl">Settings</h1>
      <nav aria-label="Settings" className="flex flex-wrap gap-1">
        <Link href="/settings" className={pill}>
          You
        </Link>
        <Link href="/settings/household" className={pill}>
          Household
        </Link>
        <Link href="/settings/categories" className={pill}>
          Categories
        </Link>
        <Link href="/settings/tags" className={pill}>
          Tags
        </Link>
        <Link href="/settings/merchants" className={pill}>
          Merchants
        </Link>
        {isAdmin && (
          <Link href="/settings/banks" className={pill}>
            Banks
          </Link>
        )}
        {me.data.manages_server && (
          <Link href="/settings/server" className={pill}>
            Server
          </Link>
        )}
        <a href="/settings/profile" className={pill(false)}>
          More in the full app
        </a>
      </nav>
      <Page />
    </div>
  );
}

function ProfileSettings() {
  const me = useMe().data;
  const save = useSaveMe();
  const picture = useSavePicture();
  const signOut = useSignOut();
  if (!me) return null;

  const error = save.error ?? picture.error ?? signOut.error;

  return (
    <>
      {error && <ErrorMessage error={error} />}
      <Card title="Profile">
        <div className="space-y-4">
          <div className="flex items-center gap-4">
            <Picture url={me.picture_url} name={me.name} className="size-14" />
            <Field label="Picture (JPEG or PNG, up to 10 MB)">
              <input
                type="file"
                accept="image/jpeg,image/png"
                className="block w-full text-primary text-sm"
                disabled={picture.isPending}
                onChange={({ target }) => {
                  const file = target.files?.[0];
                  if (file) picture.mutate(file);
                  target.value = "";
                }}
              />
            </Field>
            {me.picture_url && (
              <button type="button" className="control" disabled={picture.isPending} onClick={() => picture.mutate(null)}>
                Remove
              </button>
            )}
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="First name">
              <SavedInput value={me.first_name ?? ""} autoComplete="given-name" onSave={(first_name) => save.mutate({ first_name })} />
            </Field>
            <Field label="Last name">
              <SavedInput value={me.last_name ?? ""} autoComplete="family-name" onSave={(last_name) => save.mutate({ last_name })} />
            </Field>
          </div>
          <Field label="Email, which you sign in with">
            <SavedInput type="email" required value={me.email} autoComplete="email" onSave={(email) => save.mutate({ email })} />
          </Field>
          {me.unconfirmed_email && (
            <p className="text-secondary text-sm">
              Open the link sent to {me.unconfirmed_email} to start using it.{" "}
              <button
                type="button"
                className="font-medium text-primary underline"
                disabled={save.isPending}
                onClick={() => me.unconfirmed_email && save.mutate({ email: me.unconfirmed_email })}
              >
                Send it again
              </button>
            </p>
          )}
        </div>
      </Card>

      <Card title="Preferences">
        <div className="space-y-4">
          <Field label="Theme">
            <select className="control w-full" value={me.theme} onChange={({ target }) => save.mutate({ theme: target.value as typeof me.theme })}>
              <option value="system">Same as the device</option>
              <option value="light">Light</option>
              <option value="dark">Dark</option>
            </select>
          </Field>
          <Field label="Period shown at first">
            <select
              className="control w-full"
              value={me.default_period}
              onChange={({ target }) => save.mutate({ default_period: target.value as PeriodKey })}
            >
              {Object.entries(PERIODS).map(([key, label]) => (
                <option key={key} value={key}>
                  {label}
                </option>
              ))}
            </select>
          </Field>
          <Toggle label="Use AI" checked={me.ai_enabled} disabled={save.isPending} onChange={(ai_enabled) => save.mutate({ ai_enabled })}>
            Lets you categorize with AI, which sends transactions to the AI provider set up for this server.
          </Toggle>
        </div>
      </Card>

      <PasswordForm />
      <Passkeys />

      <Card title="Leave">
        <div className="space-y-4">
          <button type="button" className="control w-full" disabled={signOut.isPending} onClick={() => signOut.mutate()}>
            Sign out
          </button>
          <DeleteMe email={me.email} />
        </div>
      </Card>
    </>
  );
}

export function Picture({ url, name, className }: { url: string | null; name: string; className: string }) {
  return url ? (
    <img src={url} alt="" className={`${className} shrink-0 rounded-full object-cover`} />
  ) : (
    <span aria-hidden className={`${className} flex shrink-0 items-center justify-center rounded-full bg-surface-inset text-secondary text-sm`}>
      {name.charAt(0).toUpperCase()}
    </span>
  );
}

function PasswordForm() {
  const save = useSavePassword();
  const [mismatch, setMismatch] = useState(false);

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget;
    const values = new FormData(form);
    const password = String(values.get("password"));
    const differs = password !== values.get("repeated");
    setMismatch(differs);
    save.reset();
    if (!differs) save.mutate({ password, current_password: String(values.get("current")) }, { onSuccess: () => form.reset() });
  };

  return (
    <Card title="Password">
      <form className="space-y-4" onSubmit={submit}>
        {mismatch && <ErrorMessage error={new Error("The new passwords aren't the same.")} />}
        {save.error && <ErrorMessage error={save.error} />}
        {save.isSuccess && (
          <output className="block text-sm">
            Password changed. Your other devices are signed out.
          </output>
        )}
        <Field label="Current password">
          <input type="password" name="current" className="control w-full" required autoComplete="current-password" />
        </Field>
        <Field label="New password, at least 8 characters with upper and lower case, a number and a symbol">
          <input type="password" name="password" className="control w-full" required minLength={8} autoComplete="new-password" />
        </Field>
        <Field label="New password again">
          <input type="password" name="repeated" className="control w-full" required autoComplete="new-password" />
        </Field>
        <button type="submit" className="control disabled:opacity-50" disabled={save.isPending}>
          Change password
        </button>
      </form>
    </Card>
  );
}

function Passkeys() {
  const passkeys = usePasskeys();
  const add = useAddPasskey();
  const remove = useDeletePasskey();
  const error = passkeys.error ?? add.error ?? remove.error;
  // Browsers only have them on https and localhost.
  const supported = "PublicKeyCredential" in window;

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget;
    const values = new FormData(form);
    add.mutate({ name: String(values.get("name")), password: String(values.get("password")) }, { onSuccess: () => form.reset() });
  };

  return (
    <Card title="Passkeys">
      <div className="space-y-4">
        <p className="text-secondary text-sm">Sign in with your fingerprint, face or security key instead of your password.</p>
        {error && <ErrorMessage error={error} />}
        <ul className="space-y-2">
          {passkeys.data?.map(({ id, name, created_at, last_used_at }) => (
            <li key={id} className="flex items-center justify-between gap-4 text-sm">
              <span className="min-w-0">
                <span className="block truncate">{name}</span>
                <span className="block text-secondary text-xs">
                  Added {formatDate(created_at.slice(0, 10), "medium")}
                  {last_used_at && `, last used ${formatDate(last_used_at.slice(0, 10), "medium")}`}
                </span>
              </span>
              <button
                type="button"
                aria-label={`Remove ${name}`}
                className="control text-destructive"
                disabled={remove.isPending}
                onClick={() => window.confirm(`Remove "${name}"? You can't sign in with it any more.`) && remove.mutate(id)}
              >
                Remove
              </button>
            </li>
          ))}
        </ul>
        {supported ? (
          <form className="space-y-4" onSubmit={submit}>
            <Field label="Name, such as the device it's on">
              <input name="name" className="control w-full" maxLength={80} autoComplete="off" />
            </Field>
            <Field label="Your password, to confirm it's you">
              <input type="password" name="password" className="control w-full" required autoComplete="current-password" />
            </Field>
            <button type="submit" className="control disabled:opacity-50" disabled={add.isPending}>
              Add a passkey
            </button>
          </form>
        ) : (
          <p className="text-secondary text-sm">This browser can't add passkeys here. They need a secure (https) address.</p>
        )}
      </div>
    </Card>
  );
}

function DeleteMe({ email }: { email: string }) {
  const remove = useDeleteMe();
  const [typed, setTyped] = useState("");

  return (
    <details>
      <summary className="cursor-pointer text-secondary text-sm">Delete my user</summary>
      <form
        className="mt-2 space-y-2"
        onSubmit={(event) => {
          event.preventDefault();
          remove.mutate();
        }}
      >
        {remove.error && <ErrorMessage error={remove.error} />}
        <p className="text-sm">
          If you're the only one in the household, every account and transaction is deleted too. Otherwise your accounts go to an admin. This can't be
          undone.
        </p>
        <Field label={`Type ${email} to confirm`}>
          <input className="control w-full" autoComplete="off" value={typed} onChange={({ target }) => setTyped(target.value)} />
        </Field>
        <button type="submit" className="control w-full text-destructive disabled:opacity-50" disabled={typed.trim() !== email || remove.isPending}>
          Delete my user
        </button>
      </form>
    </details>
  );
}
