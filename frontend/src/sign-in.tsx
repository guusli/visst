import { Fingerprint } from "lucide-react";
import type { FormEvent, ReactNode } from "react";
import { useAcceptInvitation, useInvitation, useSignIn, useSignInWithPasskey } from "./api";
import { Card, ErrorMessage, Field, Message } from "./ui";

function Page({ title, children }: { title: string; children: ReactNode }) {
  return (
    <main className="mx-auto max-w-sm space-y-6 px-4 py-16">
      <h1 className="text-center font-medium text-2xl">{title}</h1>
      <Card>{children}</Card>
    </main>
  );
}

const formValues = (event: FormEvent<HTMLFormElement>) => {
  event.preventDefault();
  const values = new FormData(event.currentTarget);
  return (name: string) => String(values.get(name) ?? "");
};

export function SignInPage() {
  const signIn = useSignIn();
  const withPasskey = useSignInWithPasskey();
  const pending = signIn.isPending || withPasskey.isPending;
  // Closing the browser's own dialog is not an error to show.
  const cancelled = withPasskey.error?.name === "NotAllowedError";
  const error = signIn.error ?? (cancelled ? null : withPasskey.error);

  const submit = (event: FormEvent<HTMLFormElement>) => {
    const value = formValues(event);
    withPasskey.reset();
    signIn.mutate({ email: value("email"), password: value("password") });
  };

  return (
    <Page title="Sign in to visst">
      <div className="space-y-4">
        {error && <ErrorMessage error={error} />}
        <form className="space-y-4" onSubmit={submit}>
          <Field label="Email">
            <input type="email" name="email" className="control w-full" required autoComplete="username" />
          </Field>
          <Field label="Password">
            <input type="password" name="password" className="control w-full" required autoComplete="current-password" />
          </Field>
          <button type="submit" className="control w-full disabled:opacity-50" disabled={pending}>
            Sign in
          </button>
        </form>
        {"PublicKeyCredential" in window && (
          <button
            type="button"
            className="control flex w-full items-center justify-center gap-2 disabled:opacity-50"
            disabled={pending}
            onClick={() => {
              signIn.reset();
              withPasskey.mutate();
            }}
          >
            <Fingerprint className="size-4" aria-hidden />
            Sign in with a passkey
          </button>
        )}
      </div>
    </Page>
  );
}

export function JoinPage({ token }: { token: string }) {
  const invitation = useInvitation(token);
  const accept = useAcceptInvitation();

  const submit = (event: FormEvent<HTMLFormElement>) => {
    const value = formValues(event);
    accept.mutate({ token, password: value("password"), first_name: value("first_name"), last_name: value("last_name") });
  };

  if (invitation.error) {
    return (
      <Page title="Join visst">
        <ErrorMessage error={invitation.error} />
      </Page>
    );
  }
  if (!invitation.data) return <Message>Loading…</Message>;

  return (
    <Page title={`Join ${invitation.data.family_name || "the household"}`}>
      <form className="space-y-4" onSubmit={submit}>
        {accept.error && <ErrorMessage error={accept.error} />}
        <Field label="Email">
          <input type="email" className="control w-full" value={invitation.data.email} readOnly autoComplete="username" />
        </Field>
        <Field label="First name">
          <input name="first_name" className="control w-full" maxLength={255} autoComplete="given-name" />
        </Field>
        <Field label="Last name">
          <input name="last_name" className="control w-full" maxLength={255} autoComplete="family-name" />
        </Field>
        <Field label="Password: at least 8 characters, with upper and lower case, a number and a special character">
          <input type="password" name="password" className="control w-full" required minLength={8} autoComplete="new-password" />
        </Field>
        <button type="submit" className="control w-full disabled:opacity-50" disabled={accept.isPending}>
          Join
        </button>
      </form>
    </Page>
  );
}
