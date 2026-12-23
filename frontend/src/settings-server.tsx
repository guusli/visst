import type { FormEvent } from "react";
import { type ServerSettings, useMe, useSaveServerSettings, useServerSettings } from "./api";
import { Card, ErrorMessage, Field, Message, SavedInput, Toggle } from "./ui";

export function ServerSettingsPage() {
  const { data: settings, error, refetch } = useServerSettings();
  const save = useSaveServerSettings();
  const isSuperAdmin = useMe().data?.role === "super_admin";

  if (error) return <ErrorMessage error={error} onRetry={refetch} />;
  if (!settings) return <Message>Loading…</Message>;

  const isLocked = (field: string) => settings.locked.includes(field);

  return (
    <>
      {save.error && <ErrorMessage error={save.error} />}
      {settings.locked.length > 0 && <p className="text-secondary text-sm">What's grayed out is set in the server's environment.</p>}

      <Card title="Daily updates">
        <div className="space-y-4">
          <Toggle
            label="Sync the banks every day"
            checked={settings.auto_sync_enabled}
            disabled={save.isPending}
            onChange={(auto_sync_enabled) => save.mutate({ auto_sync_enabled })}
          >
            Fetches new transactions and balances for every connected account.
          </Toggle>
          <Field label={`Time (${settings.auto_sync_timezone})`}>
            <SavedInput
              type="time"
              required
              disabled={!settings.auto_sync_enabled}
              value={settings.auto_sync_time}
              onSave={(auto_sync_time) => save.mutate({ auto_sync_time })}
            />
          </Field>
          <Toggle
            label="Fetch exchange rates every day"
            checked={settings.market_data_sync_enabled}
            disabled={save.isPending}
            onChange={(market_data_sync_enabled) => save.mutate({ market_data_sync_enabled })}
          >
            Needed for accounts in another currency.
          </Toggle>
          <Field label={`Time for exchange rates (${settings.market_data_sync_timezone})`}>
            <SavedInput
              type="time"
              required
              disabled={!settings.market_data_sync_enabled}
              value={settings.market_data_sync_time}
              onSave={(market_data_sync_time) => save.mutate({ market_data_sync_time })}
            />
          </Field>
        </div>
      </Card>

      <AiForm settings={settings} isLocked={isLocked} />

      <Card title="Merchant logos">
        <div className="space-y-4">
          <Field label="Brandfetch client id, for logos found through a merchant's website">
            <SavedInput
              value={settings.brand_fetch_client_id ?? ""}
              disabled={isLocked("brand_fetch_client_id")}
              autoComplete="off"
              onSave={(id) => save.mutate({ brand_fetch_client_id: id || null })}
            />
          </Field>
          <Toggle
            label="Sharper logos"
            checked={settings.brand_fetch_high_res_logos}
            disabled={isLocked("brand_fetch_high_res_logos") || save.isPending}
            onChange={(brand_fetch_high_res_logos) => save.mutate({ brand_fetch_high_res_logos })}
          >
            Larger images, for sharp screens.
          </Toggle>
        </div>
      </Card>

      {isSuperAdmin && (
        <Card title="Signing up">
          <div className="space-y-4">
            <Field label="Who can make a new user, besides those you invite to your household">
              <select
                className="control w-full"
                value={settings.onboarding_state}
                onChange={({ target }) => save.mutate({ onboarding_state: target.value as ServerSettings["onboarding_state"] })}
              >
                <option value="open">Anyone who can open the sign-up page</option>
                <option value="closed">Nobody</option>
                <option value="invite_only">Those with a code, made in the full app</option>
              </select>
            </Field>
            <Toggle
              label="Confirm a new email"
              checked={settings.require_email_confirmation}
              disabled={save.isPending}
              onChange={(require_email_confirmation) => save.mutate({ require_email_confirmation })}
            >
              Someone who changes their email has to open a link sent to it. Needs a server that can send email.
            </Toggle>
          </div>
        </Card>
      )}
    </>
  );
}

// Saved together, since another provider's address needs a model.
function AiForm({ settings, isLocked }: { settings: ServerSettings; isLocked: (field: string) => boolean }) {
  const save = useSaveServerSettings();
  // Shows what was saved, without losing what's typed when another setting changes.
  const savedKey = JSON.stringify([
    settings.openai_access_token_set,
    settings.openai_uri_base,
    settings.openai_model,
    settings.openai_json_mode,
    settings.llm_max_items_per_call,
    settings.openai_request_timeout,
  ]);

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget;
    // Fields that are locked are disabled, which leaves them out.
    const values = new FormData(form);
    const text = (name: string) => (values.has(name) ? { [name]: String(values.get(name)).trim() || null } : {});
    const number = (name: string) => (values.has(name) ? { [name]: Number(values.get(name)) || null } : {});
    const key = String(values.get("openai_access_token") ?? "").trim();

    save.mutate(
      {
        ...(values.has("remove_key") ? { openai_access_token: null } : key && { openai_access_token: key }),
        ...text("openai_uri_base"),
        ...text("openai_model"),
        ...text("openai_json_mode"),
        ...number("llm_max_items_per_call"),
        ...number("openai_request_timeout"),
      },
      { onSuccess: () => form.reset() },
    );
  };

  return (
    <Card title="AI">
      <form key={savedKey} className="space-y-4" onSubmit={submit}>
        {save.error && <ErrorMessage error={save.error} />}
        {save.isSuccess && (
          <output className="block text-sm">
            Saved.
          </output>
        )}
        <Field label={settings.openai_access_token_set ? "API key (saved; enter another to replace it)" : "API key"}>
          <input type="password" name="openai_access_token" className="control w-full disabled:opacity-50" disabled={isLocked("openai_access_token")} autoComplete="off" />
        </Field>
        {settings.openai_access_token_set && !isLocked("openai_access_token") && (
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" name="remove_key" className="size-4" />
            Remove the saved key
          </label>
        )}
        <Field label="Address of another provider, instead of OpenAI">
          <input
            type="url"
            name="openai_uri_base"
            className="control w-full disabled:opacity-50"
            placeholder="https://api.openai.com/v1"
            defaultValue={settings.openai_uri_base ?? ""}
            disabled={isLocked("openai_uri_base")}
          />
        </Field>
        <Field label="Model, required for another provider">
          <input
            name="openai_model"
            className="control w-full disabled:opacity-50"
            autoComplete="off"
            defaultValue={settings.openai_model ?? ""}
            disabled={isLocked("openai_model")}
          />
        </Field>
        <details>
          <summary className="cursor-pointer text-secondary text-sm">For local models</summary>
          <div className="mt-2 space-y-4">
            <Field label="How answers are asked for">
              <select
                name="openai_json_mode"
                className="control w-full disabled:opacity-50"
                defaultValue={settings.openai_json_mode ?? ""}
                disabled={isLocked("openai_json_mode")}
              >
                <option value="">Try what works</option>
                <option value="strict">Strict JSON schema</option>
                <option value="json_object">JSON object</option>
                <option value="none">Plain text</option>
              </select>
            </Field>
            <Field label="Transactions per request">
              <input
                type="number"
                name="llm_max_items_per_call"
                min={1}
                className="control w-full disabled:opacity-50"
                placeholder="Default"
                defaultValue={settings.llm_max_items_per_call ?? ""}
                disabled={isLocked("llm_max_items_per_call")}
              />
            </Field>
            <Field label="Seconds to wait for an answer">
              <input
                type="number"
                name="openai_request_timeout"
                min={1}
                className="control w-full disabled:opacity-50"
                placeholder="Default"
                defaultValue={settings.openai_request_timeout ?? ""}
                disabled={isLocked("openai_request_timeout")}
              />
            </Field>
          </div>
        </details>
        <button type="submit" className="control disabled:opacity-50" disabled={save.isPending}>
          Save
        </button>
      </form>
    </Card>
  );
}
