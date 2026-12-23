import type { FormEvent } from "react";
import { type Role, useClearCache, useFamily, useInvite, useMe, useRemoveFromFamily, useSaveFamily } from "./api";
import { formatDate } from "./format";
import { Picture } from "./settings";
import { Card, ErrorMessage, Field, Message, SavedInput, Toggle } from "./ui";

const ROLES: Record<Role, string> = { guest: "Guest", member: "Member", admin: "Admin", super_admin: "Admin of the server" };

export function HouseholdSettings() {
  const me = useMe().data;
  const { data: family, error, refetch } = useFamily();
  const save = useSaveFamily();
  const removeMember = useRemoveFromFamily("members");
  const removeInvitation = useRemoveFromFamily("invitations");
  const clearCache = useClearCache();

  if (error) return <ErrorMessage error={error} onRetry={refetch} />;
  if (!family || !me) return <Message>Loading…</Message>;

  const isAdmin = me.role === "admin" || me.role === "super_admin";
  const isGuest = me.role === "guest";
  const failed = save.error ?? removeMember.error ?? removeInvitation.error;

  return (
    <>
      {failed && <ErrorMessage error={failed} />}
      <Card title="Household">
        <div className="space-y-4">
          <Field label="Name">
            <SavedInput required disabled={!isAdmin} value={family.name ?? ""} onSave={(name) => save.mutate({ name })} />
          </Field>
          <Field label="Country">
            <select
              className="control w-full"
              disabled={isGuest}
              value={family.country ?? ""}
              onChange={({ target }) => save.mutate({ country: target.value })}
            >
              {!family.country && <option value="">Not chosen</option>}
              <Options options={family.countries} />
            </select>
          </Field>
          <Field label="Time zone">
            <select
              className="control w-full"
              disabled={isGuest}
              value={family.timezone ?? ""}
              onChange={({ target }) => save.mutate({ timezone: target.value })}
            >
              {!family.timezone && <option value="">Not chosen</option>}
              <Options options={family.timezones} />
            </select>
          </Field>
          <Field label="Day a month starts on, such as payday">
            <select
              className="control w-full"
              disabled={isGuest}
              value={family.month_start_day}
              onChange={({ target }) => save.mutate({ month_start_day: Number(target.value) })}
            >
              {Array.from({ length: 28 }, (_, index) => index + 1).map((day) => (
                <option key={day} value={day}>
                  {day}
                </option>
              ))}
            </select>
          </Field>
          <Toggle
            label="Share new accounts"
            checked={family.default_account_sharing === "shared"}
            disabled={!isAdmin || save.isPending}
            onChange={(shared) => save.mutate({ default_account_sharing: shared ? "shared" : "private" })}
          >
            Everyone in the household sees an account that's added. Otherwise only its owner does, until it's shared.
          </Toggle>
          <Toggle
            label="Tidy up transaction names"
            checked={family.auto_generate_transaction_names}
            disabled={!isAdmin || save.isPending}
            onChange={(auto_generate_transaction_names) => save.mutate({ auto_generate_transaction_names })}
          >
            Uses a readable name instead of the bank's own text.
          </Toggle>
        </div>
      </Card>

      <Card title="Members">
        <ul className="space-y-3">
          {family.members.map(({ id, name, email, role, picture_url }) => (
            <li key={id} className="flex items-center gap-3 text-sm">
              <Picture url={picture_url} name={name} className="size-9" />
              <span className="mr-auto min-w-0">
                <span className="block truncate">{name}</span>
                <span className="block truncate text-secondary text-xs">
                  {ROLES[role]}, {email}
                </span>
              </span>
              {isAdmin && id !== me.id && (
                <button
                  type="button"
                  aria-label={`Remove ${name}`}
                  className="control text-destructive"
                  disabled={removeMember.isPending}
                  onClick={() =>
                    window.confirm(`Remove ${name}? They can't sign in any more, and their accounts go to an admin. This can't be undone.`) &&
                    removeMember.mutate(id)
                  }
                >
                  Remove
                </button>
              )}
            </li>
          ))}
          {family.invitations.map(({ id, email, role, expires_at, url }) => (
            <li key={id} className="space-y-2 text-sm">
              <div className="flex items-center gap-3">
                <span className="mr-auto min-w-0">
                  <span className="block truncate">{email}</span>
                  <span className="block text-secondary text-xs">
                    Invited as {ROLES[role].toLowerCase()}, until {formatDate(expires_at.slice(0, 10), "medium")}
                  </span>
                </span>
                {isAdmin && (
                  <button
                    type="button"
                    aria-label={`Withdraw the invitation for ${email}`}
                    className="control text-destructive"
                    disabled={removeInvitation.isPending}
                    onClick={() => window.confirm(`Withdraw the invitation for ${email}?`) && removeInvitation.mutate(id)}
                  >
                    Withdraw
                  </button>
                )}
              </div>
              {url && (
                <Field label={family.invitations_emailed ? "The link in the email" : "Send this link yourself, since this server sends no email"}>
                  <input className="control w-full" readOnly value={url} onFocus={({ target }) => target.select()} />
                </Field>
              )}
            </li>
          ))}
        </ul>
        {isAdmin && <InviteForm />}
      </Card>

      {isAdmin && (
        <Card title="Start over with balances">
          <div className="space-y-4">
            <p className="text-secondary text-sm">
              Fetches exchange rates again and recalculates every balance. Transactions are kept. Balances look wrong until it's done.
            </p>
            {clearCache.error && <ErrorMessage error={clearCache.error} />}
            {clearCache.isSuccess && (
              <output className="block text-sm">
                Started. It may take a few minutes.
              </output>
            )}
            <button
              type="button"
              className="control disabled:opacity-50"
              disabled={clearCache.isPending || clearCache.isSuccess}
              onClick={() => window.confirm("Recalculate every balance?") && clearCache.mutate()}
            >
              Recalculate
            </button>
          </div>
        </Card>
      )}
    </>
  );
}

function Options({ options }: { options: { value: string; label: string }[] }) {
  return options.map(({ value, label }) => (
    <option key={value} value={value}>
      {label}
    </option>
  ));
}

function InviteForm() {
  const invite = useInvite();

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget;
    const values = new FormData(form);
    invite.mutate({ email: String(values.get("email")), role: values.get("role") as "guest" | "member" | "admin" }, { onSuccess: () => form.reset() });
  };

  return (
    <form className="mt-4 space-y-4 border-secondary border-t pt-4" onSubmit={submit}>
      {invite.error && <ErrorMessage error={invite.error} />}
      <Field label="Email of the one to invite">
        <input type="email" name="email" className="control w-full" required autoComplete="off" />
      </Field>
      <Field label="Role">
        <select name="role" className="control w-full" defaultValue="member">
          <option value="guest">Guest: only looks, apart from accounts shared with more rights</option>
          <option value="member">Member: manages their own accounts and the shared lists</option>
          <option value="admin">Admin: also manages members and settings</option>
        </select>
      </Field>
      <button type="submit" className="control disabled:opacity-50" disabled={invite.isPending}>
        Invite
      </button>
    </form>
  );
}
