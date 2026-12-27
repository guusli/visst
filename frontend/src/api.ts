import { QueryClient, keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import createClient from "openapi-fetch";
import type { components, operations, paths } from "./api-schema";

export type Transaction = components["schemas"]["Transaction"];
export type Category = components["schemas"]["Category"];
export type Tag = components["schemas"]["Tag"];
export type Merchant = components["schemas"]["Merchant"];
export type Dashboard = components["schemas"]["Dashboard"];
export type PeriodKey = components["schemas"]["PeriodKey"];
export type DashboardQuery = NonNullable<operations["getDashboard"]["parameters"]["query"]>;
export type TransactionQuery = NonNullable<operations["listTransactions"]["parameters"]["query"]>;
export type TransactionChanges = operations["updateTransaction"]["requestBody"]["content"]["application/json"];
export type BulkChanges = operations["bulkUpdateTransactions"]["requestBody"]["content"]["application/json"];
export type TransactionDetails = components["schemas"]["TransactionDetails"];
export type Account = components["schemas"]["Account"];
export type AccountDetails = components["schemas"]["AccountDetails"];
export type AccountChanges = operations["updateAccount"]["requestBody"]["content"]["application/json"];
export type BalanceUpdate = components["schemas"]["BalanceUpdate"];
export type SharePermission = components["schemas"]["SharePermission"];
export type Split = components["schemas"]["Split"];
export type SplitPart = operations["splitTransaction"]["requestBody"]["content"]["application/json"]["parts"][number];
type TransactionPage = operations["listTransactions"]["responses"]["200"]["content"]["application/json"];

const client = createClient<paths>({ baseUrl: "/api/v1" });

class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
  }
}

async function unwrap<TData>(request: Promise<{ data?: TData; error?: { error?: string }; response: Response }>) {
  const { data, error, response } = await request;
  if (response.status === 401) {
    toSignIn();
    return new Promise<never>(() => {});
  }
  if (data === undefined) {
    throw new ApiError(error?.error ?? "Something went wrong. Try again.", response.status);
  }
  return data;
}

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      retry: (failures, error) => failures < 2 && !(error instanceof ApiError && error.status < 500),
    },
  },
});

const meQuery = { queryKey: ["me"], queryFn: () => unwrap(client.GET("/me")), staleTime: Number.POSITIVE_INFINITY };

export const useMe = () => useQuery(meQuery);

export const useAccounts = (include_inactive = false) =>
  useQuery({
    queryKey: ["accounts", include_inactive],
    queryFn: async () => (await unwrap(client.GET("/accounts", { params: { query: { include_inactive } } }))).accounts,
  });

export const useAccount = (id: string) =>
  useQuery({
    queryKey: ["account", id, "details"],
    queryFn: async () => {
      const wasSyncing = queryClient.getQueryData<AccountDetails>(["account", id, "details"])?.details.syncing;
      const account = await unwrap(client.GET("/accounts/{id}", { params: { path: { id } } }));
      // The chart and the lists show old balances until the sync is done.
      if (wasSyncing && !account.details.syncing) {
        for (const queryKey of [["account", id, "balances"], ["account", id, "updates"], ["accounts"]]) {
          queryClient.invalidateQueries({ queryKey });
        }
      }
      return account;
    },
    refetchInterval: ({ state }) => (state.data?.details.syncing ? 2_000 : false),
  });

export const useBalances = (id: string, period?: PeriodKey) =>
  useQuery({
    queryKey: ["account", id, "balances", period],
    queryFn: () => unwrap(client.GET("/accounts/{id}/balances", { params: { path: { id }, query: { period } } })),
    placeholderData: keepPreviousData,
  });

export const useBalanceUpdates = (account_id: string, page: number) =>
  useQuery({
    queryKey: ["account", account_id, "updates", page],
    queryFn: () =>
      unwrap(client.GET("/accounts/{account_id}/balance_updates", { params: { path: { account_id }, query: { page, per_page: 10 } } })),
    placeholderData: keepPreviousData,
  });

export const useSharing = (account_id: string) =>
  useQuery({
    queryKey: ["account", account_id, "sharing"],
    queryFn: () => unwrap(client.GET("/accounts/{account_id}/sharing", { params: { path: { account_id } } })),
  });

const categoriesQuery = { queryKey: ["categories"], queryFn: () => unwrap(client.GET("/categories")) };
export const useCategories = () => useQuery({ ...categoriesQuery, select: ({ categories }) => categories });
export const useCategoriesLocked = () => useQuery({ ...categoriesQuery, select: ({ locked }) => locked }).data ?? false;

export const useDashboard = (query: DashboardQuery) =>
  useQuery({
    queryKey: ["dashboard", query],
    queryFn: () => unwrap(client.GET("/dashboard", { params: { query } })),
    placeholderData: keepPreviousData,
  });

export const useTransactions = (query: TransactionQuery) =>
  useQuery({
    queryKey: ["transactions", query],
    queryFn: () => unwrap(client.GET("/transactions", { params: { query } })),
    placeholderData: keepPreviousData,
  });

export const useUncategorized = (skip: number) =>
  useQuery({
    queryKey: ["uncategorized", skip],
    queryFn: () => unwrap(client.GET("/transactions/uncategorized", { params: { query: { skip } } })),
    placeholderData: keepPreviousData,
    // Bank sync and edits elsewhere change it.
    staleTime: 0,
  });

export function useAutoCategorize() {
  return useMutation({
    mutationFn: async () => unwrap(client.POST("/transactions/auto_categorize", { params: { header: await csrfHeader() } })),
  });
}

const merchantsQuery = { queryKey: ["merchants"], queryFn: () => unwrap(client.GET("/merchants")) };
export const useMerchants = () => useQuery({ ...merchantsQuery, select: ({ merchants }) => merchants });
export const useRemovedMerchantIds = () => useQuery({ ...merchantsQuery, select: ({ removed_ids }) => removed_ids }).data ?? [];

export const useTags = () => useQuery({ queryKey: ["tags"], queryFn: async () => (await unwrap(client.GET("/tags"))).tags });

export const useTransaction = (id: string) =>
  useQuery({
    queryKey: ["transaction", id],
    queryFn: () => unwrap(client.GET("/transactions/{id}", { params: { path: { id } } })),
  });

const csrfHeader = async () => ({ "X-CSRF-Token": (await queryClient.ensureQueryData(meQuery)).csrf_token });

const refreshLists = () =>
  Promise.all(["transactions", "uncategorized", "dashboard", "accounts", "account"].map((key) => queryClient.invalidateQueries({ queryKey: [key] })));

export function useUpdateTransaction() {
  return useMutation({
    // One at a time, so an older answer can't overwrite a newer one.
    scope: { id: "transaction" },
    mutationFn: async ({ id, changes }: { id: string; changes: TransactionChanges }) =>
      unwrap(client.PATCH("/transactions/{id}", { params: { path: { id }, header: await csrfHeader() }, body: changes })),
    onSuccess: (saved) => {
      const changed = saved.transaction;
      queryClient.setQueryData(["transaction", changed.id], saved);
      // The row stays where it is, even if it no longer matches the filters,
      // so the list doesn't jump while someone works through it.
      queryClient.setQueriesData<TransactionPage>({ queryKey: ["transactions"] }, (page) =>
        page && {
          ...page,
          transactions: page.transactions.map((row) => (row.id === changed.id ? changed : row)),
        },
      );
      queryClient.invalidateQueries({ queryKey: ["transactions"], refetchType: "none" });
      for (const key of ["dashboard", "accounts", "account"]) queryClient.invalidateQueries({ queryKey: [key] });
    },
  });
}

export function useDeleteTransaction() {
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await client.DELETE("/transactions/{id}", { params: { path: { id }, header: await csrfHeader() } });
      if (!response.ok) await unwrap(Promise.resolve({ error, response }));
    },
    onSuccess: refreshLists,
  });
}

// Splits the transaction into the parts, or puts it back together without any.
export function useSplit(id: string) {
  return useMutation({
    mutationFn: async (parts: SplitPart[] | null) => {
      const params = { path: { id }, header: await csrfHeader() };
      return parts
        ? unwrap(client.PUT("/transactions/{id}/split", { params, body: { parts } }))
        : unwrap(client.DELETE("/transactions/{id}/split", { params }));
    },
    onSuccess: showSaved,
  });
}

export const useTransferCandidates = (id: string) =>
  useQuery({
    queryKey: ["transaction", id, "transfer candidates"],
    queryFn: () => unwrap(client.GET("/transactions/{id}/transfer_candidates", { params: { path: { id } } })),
  });

// For what also changes another transaction: every opened one is read again.
const showSaved = (saved: TransactionDetails) => {
  const { id } = saved.transaction;
  // Removing the one that's open would leave it showing its old state.
  queryClient.removeQueries({ queryKey: ["transaction"], predicate: ({ queryKey }) => queryKey.length > 2 || queryKey[1] !== id });
  queryClient.setQueryData(["transaction", id], saved);
  refreshLists();
};

// Links the other side, or unlinks it without one.
export function useTransfer(id: string) {
  return useMutation({
    mutationFn: async (other: { transaction_id: string } | { account_id: string } | null) => {
      const params = { path: { id }, header: await csrfHeader() };
      return other
        ? unwrap(client.PUT("/transactions/{id}/transfer", { params, body: other }))
        : unwrap(client.DELETE("/transactions/{id}/transfer", { params }));
    },
    onSuccess: showSaved,
  });
}

export const attachmentUrl = (transactionId: string, attachmentId: string) =>
  `/api/v1/transactions/${transactionId}/attachments/${attachmentId}`;

export function useAttach(id: string) {
  return useMutation({
    mutationFn: async (files: File[]) => {
      const form = new FormData();
      for (const file of files) form.append("attachments[]", file);
      return unwrap(
        client.POST("/transactions/{id}/attachments", {
          params: { path: { id }, header: await csrfHeader() },
          body: { "attachments[]": [] },
          bodySerializer: () => form,
        }),
      );
    },
    onSuccess: (saved) => queryClient.setQueryData(["transaction", id], saved),
  });
}

export function useDeleteAttachment(id: string) {
  return useMutation({
    mutationFn: async (attachment_id: string) =>
      unwrap(client.DELETE("/transactions/{id}/attachments/{attachment_id}", { params: { path: { id, attachment_id }, header: await csrfHeader() } })),
    onSuccess: (saved) => queryClient.setQueryData(["transaction", id], saved),
  });
}

export const useDuplicateCandidates = (id: string) =>
  useQuery({
    queryKey: ["transaction", id, "duplicate candidates"],
    queryFn: async () => (await unwrap(client.GET("/transactions/{id}/duplicate_candidates", { params: { path: { id } } }))).transactions,
  });

export function useUnlockTransaction(id: string) {
  return useMutation({
    mutationFn: async () => unwrap(client.POST("/transactions/{id}/unlock", { params: { path: { id }, header: await csrfHeader() } })),
    onSuccess: showSaved,
  });
}

// Merges into the booked transaction, or dismisses the suggestion without one.
export function useDuplicate(id: string) {
  return useMutation({
    mutationFn: async (into_id: string | null) => {
      const params = { path: { id }, header: await csrfHeader() };
      return into_id
        ? unwrap(client.POST("/transactions/{id}/merge", { params, body: { into_id } }))
        : unwrap(client.POST("/transactions/{id}/dismiss_duplicate", { params }));
    },
    onSuccess: showSaved,
  });
}

export function useBulkUpdate() {
  return useMutation({
    mutationFn: async (body: BulkChanges) =>
      unwrap(client.POST("/transactions/bulk_update", { params: { header: await csrfHeader() }, body })),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: ["transaction"] });
      return refreshLists();
    },
  });
}

export function useBulkDelete() {
  return useMutation({
    mutationFn: async (transaction_ids: string[]) =>
      unwrap(client.POST("/transactions/bulk_delete", { params: { header: await csrfHeader() }, body: { transaction_ids } })),
    onSuccess: refreshLists,
  });
}

export function useUpdateAccount(id: string) {
  return useMutation({
    scope: { id: "account" },
    mutationFn: async (body: AccountChanges) =>
      unwrap(client.PATCH("/accounts/{id}", { params: { path: { id }, header: await csrfHeader() }, body })),
    onSuccess: (saved) => {
      queryClient.setQueryData(["account", id, "details"], saved);
      queryClient.invalidateQueries({ queryKey: ["account", id, "updates"] });
      for (const key of ["transactions", "dashboard", "accounts"]) queryClient.invalidateQueries({ queryKey: [key] });
    },
  });
}

export function useDeleteAccount(id: string) {
  return useMutation({
    mutationFn: async () => {
      const { error, response } = await client.DELETE("/accounts/{id}", { params: { path: { id }, header: await csrfHeader() } });
      if (!response.ok) await unwrap(Promise.resolve({ error, response }));
    },
    onSuccess: () => {
      for (const key of ["transactions", "dashboard", "accounts"]) queryClient.invalidateQueries({ queryKey: [key] });
    },
  });
}

export function useShareAccount(account_id: string) {
  return useMutation({
    scope: { id: "sharing" },
    mutationFn: async (body: { user_id: string; permission: SharePermission | null }) =>
      unwrap(client.PATCH("/accounts/{account_id}/sharing", { params: { path: { account_id }, header: await csrfHeader() }, body })),
    onSuccess: (sharing) => queryClient.setQueryData(["account", account_id, "sharing"], sharing),
  });
}

// Adds a balance update, or corrects the one with the given id.
export function useSaveBalanceUpdate(account_id: string) {
  return useMutation({
    mutationFn: async ({ id, ...body }: { id?: string; date: string; amount: string }) =>
      id
        ? unwrap(client.PATCH("/balance_updates/{id}", { params: { path: { id }, header: await csrfHeader() }, body }))
        : unwrap(client.POST("/accounts/{account_id}/balance_updates", { params: { path: { account_id }, header: await csrfHeader() }, body })),
    onSuccess: refreshLists,
  });
}

export function useDeleteBalanceUpdate() {
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await client.DELETE("/balance_updates/{id}", { params: { path: { id }, header: await csrfHeader() } });
      if (!response.ok) await unwrap(Promise.resolve({ error, response }));
    },
    onSuccess: refreshLists,
  });
}

export type Label = "categories" | "tags" | "merchants";
export type LabelFields = { name: string; color?: string; icon?: string; parent_id?: string | null; website_url?: string | null };

// Categories, tags and merchants show up in nearly everything.
const refreshAll = () => queryClient.invalidateQueries({ predicate: ({ queryKey }) => queryKey[0] !== "me" });

// Without an id it adds a new one. `logo` is a new file, or null to remove the uploaded one.
export function useSaveLabel(kind: Label) {
  return useMutation({
    mutationFn: async ({ id, fields, logo }: { id?: string; fields: LabelFields; logo?: File | null }) => {
      const header = await csrfHeader();
      const saved = id
        ? await unwrap(client.PATCH(`/${kind}/{id}`, { params: { path: { id }, header }, body: fields }))
        : await unwrap(client.POST(`/${kind}`, { params: { header }, body: fields }));
      if (logo === undefined) return;

      const params = { path: { id: saved.id }, header };
      const form = new FormData();
      if (logo) form.append("logo", logo);
      try {
        await (logo
          ? unwrap(client.PUT("/merchants/{id}/logo", { params, body: { logo: "" }, bodySerializer: () => form }))
          : unwrap(client.DELETE("/merchants/{id}/logo", { params })));
      } catch (error) {
        throw new LogoError(error instanceof Error ? error.message : String(error), saved.id);
      }
    },
    onSettled: refreshAll,
  });
}

// The rest was saved, under this id, so trying again must not add it twice.
export class LogoError extends Error {
  constructor(
    message: string,
    readonly id: string,
  ) {
    super(`Everything but the logo was saved. ${message}`);
  }
}

export function useDeleteLabel(kind: Label) {
  return useMutation({
    mutationFn: async ({ id, replacement_id }: { id: string; replacement_id?: string }) => {
      const { error, response } = await client.DELETE(`/${kind}/{id}`, {
        params: { path: { id }, query: { replacement_id }, header: await csrfHeader() },
      });
      if (!response.ok) await unwrap(Promise.resolve({ error, response }));
    },
    onSuccess: refreshAll,
  });
}

export function useMergeLabels(kind: "categories" | "merchants") {
  return useMutation({
    mutationFn: async (body: { target_id: string; source_ids: string[] }) =>
      unwrap(client.POST(`/${kind}/merge`, { params: { header: await csrfHeader() }, body })),
    onSuccess: refreshAll,
  });
}

export function useAddDefaultCategories() {
  return useMutation({
    mutationFn: async () => unwrap(client.POST("/categories/defaults", { params: { header: await csrfHeader() } })),
    onSuccess: refreshAll,
  });
}

export type Me = components["schemas"]["Me"];
export type MeChanges = operations["updateMe"]["requestBody"]["content"]["application/json"];
export type FamilyChanges = operations["updateFamily"]["requestBody"]["content"]["application/json"];
export type ServerSettings = components["schemas"]["ServerSettings"];
export type ServerSettingsChanges = operations["updateServerSettings"]["requestBody"]["content"]["application/json"];
export type Role = components["schemas"]["Role"];
type Empty = Promise<{ error?: { error?: string }; response: Response }>;

// For answers without a body.
async function unwrapEmpty(request: Empty) {
  const { error, response } = await request;
  if (!response.ok) await unwrap(Promise.resolve({ error, response }));
}

const showMe = (me: Me) => {
  queryClient.setQueryData(["me"], me);
  refreshAll();
};

export const useSaveMe = () =>
  useMutation({
    mutationFn: async (body: MeChanges) => unwrap(client.PATCH("/me", { params: { header: await csrfHeader() }, body })),
    onSuccess: showMe,
  });

export const useSavePicture = () =>
  useMutation({
    mutationFn: async (picture: File | null) => {
      const params = { header: await csrfHeader() };
      if (!picture) return unwrap(client.DELETE("/me/picture", { params }));
      const form = new FormData();
      form.append("picture", picture);
      return unwrap(client.PUT("/me/picture", { params, body: { picture: "" }, bodySerializer: () => form }));
    },
    onSuccess: showMe,
  });

export const useSavePassword = () =>
  useMutation({
    mutationFn: async (body: { password: string; current_password: string }) =>
      unwrapEmpty(client.PUT("/me/password", { params: { header: await csrfHeader() }, body })),
  });

const toSignIn = () => window.location.assign("/sign-in");

// A full load, so nothing of an earlier session stays in memory.
const toApp = () => window.location.assign("/");

export const useSignIn = () =>
  useMutation({
    mutationFn: async (body: { email: string; password: string }) => unwrapEmpty(client.POST("/session", { body })),
    onSuccess: toApp,
  });

export const useSignInWithPasskey = () =>
  useMutation({
    mutationFn: async () => {
      const { options } = await unwrap(client.POST("/session/passkey-options"));
      const credential = await navigator.credentials.get({
        publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(options as unknown as PublicKeyCredentialRequestOptionsJSON),
      });
      if (!credential) throw new Error("No passkey was used.");
      return unwrapEmpty(client.POST("/session/passkey", { body: { credential: (credential as PublicKeyCredential).toJSON() } }));
    },
    onSuccess: toApp,
  });

export const useInvitation = (token: string) =>
  useQuery({ queryKey: ["invitation", token], queryFn: () => unwrap(client.POST("/invitations/lookup", { body: { token } })) });

export const useAcceptInvitation = () =>
  useMutation({
    mutationFn: async (body: { token: string; password: string; first_name: string; last_name: string }) =>
      unwrapEmpty(client.POST("/invitations/accept", { body })),
    onSuccess: toApp,
  });

export const useSignOut = () =>
  useMutation({ mutationFn: async () => unwrapEmpty(client.DELETE("/session", { params: { header: await csrfHeader() } })), onSuccess: toSignIn });

export const useDeleteMe = () =>
  useMutation({ mutationFn: async () => unwrapEmpty(client.DELETE("/me", { params: { header: await csrfHeader() } })), onSuccess: toSignIn });

export const usePasskeys = () =>
  useQuery({ queryKey: ["passkeys"], queryFn: async () => (await unwrap(client.GET("/me/passkeys"))).passkeys });

export const useAddPasskey = () =>
  useMutation({
    mutationFn: async ({ name, password }: { name: string; password: string }) => {
      const params = { header: await csrfHeader() };
      const { options } = await unwrap(client.POST("/me/passkeys/options", { params, body: { password } }));
      const credential = await navigator.credentials.create({
        publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(options as unknown as PublicKeyCredentialCreationOptionsJSON),
      });
      if (!credential) throw new Error("No passkey was made.");
      return unwrap(client.POST("/me/passkeys", { params, body: { name, password, credential: (credential as PublicKeyCredential).toJSON() } }));
    },
    onSuccess: ({ passkeys }) => queryClient.setQueryData(["passkeys"], passkeys),
  });

export const useDeletePasskey = () =>
  useMutation({
    mutationFn: async (id: string) => unwrapEmpty(client.DELETE("/me/passkeys/{id}", { params: { path: { id }, header: await csrfHeader() } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["passkeys"] }),
  });

export const useFamily = () => useQuery({ queryKey: ["family"], queryFn: () => unwrap(client.GET("/family")) });

export const useSaveFamily = () =>
  useMutation({
    mutationFn: async (body: FamilyChanges) => unwrap(client.PATCH("/family", { params: { header: await csrfHeader() }, body })),
    // Every period and date depends on it.
    onSuccess: () => queryClient.invalidateQueries(),
  });

export const useInvite = () =>
  useMutation({
    mutationFn: async (body: { email: string; role: "guest" | "member" | "admin" }) =>
      unwrap(client.POST("/family/invitations", { params: { header: await csrfHeader() }, body })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["family"] }),
  });

export const useRemoveFromFamily = (kind: "members" | "invitations") =>
  useMutation({
    mutationFn: async (id: string) => unwrapEmpty(client.DELETE(`/family/${kind}/{id}`, { params: { path: { id }, header: await csrfHeader() } })),
    onSuccess: refreshAll,
  });

export const useClearCache = () =>
  useMutation({ mutationFn: async () => unwrapEmpty(client.POST("/family/clear_cache", { params: { header: await csrfHeader() } })) });

export const useServerSettings = () => useQuery({ queryKey: ["server-settings"], queryFn: () => unwrap(client.GET("/server_settings")) });

export const useSaveServerSettings = () =>
  useMutation({
    mutationFn: async (body: ServerSettingsChanges) =>
      unwrap(client.PATCH("/server_settings", { params: { header: await csrfHeader() }, body })),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["server-settings"] }),
  });

export type BankConnection = components["schemas"]["BankConnection"];
export type BankConnections = components["schemas"]["BankConnections"];
export type BankChoice = operations["setUpBankAccounts"]["requestBody"]["content"]["application/json"]["accounts"][number];
type BankSettings = operations["updateBankConnection"]["requestBody"]["content"]["application/json"];
type NewBankConnection = operations["addBankConnection"]["requestBody"]["content"]["application/json"];

const isSyncing = (data?: BankConnections) => data?.connections.some(({ syncing }) => syncing) ?? false;

export const useBankConnections = () =>
  useQuery({
    queryKey: ["bank-connections"],
    queryFn: async () => {
      const wasSyncing = isSyncing(queryClient.getQueryData(["bank-connections"]));
      const data = await unwrap(client.GET("/bank_connections"));
      // Everything else shows old numbers until the sync is done.
      if (wasSyncing && !isSyncing(data)) refreshOthers("bank-connections");
      return data;
    },
    refetchInterval: ({ state }) => (isSyncing(state.data) ? 2_000 : false),
  });

export const useSync = () =>
  useQuery({
    queryKey: ["sync"],
    queryFn: async () => {
      const wasSyncing = queryClient.getQueryData<{ syncing: boolean }>(["sync"])?.syncing;
      const sync = await unwrap(client.GET("/sync"));
      if (wasSyncing && !sync.syncing) refreshOthers("sync");
      return sync;
    },
    refetchInterval: ({ state }) => (state.data?.syncing ? 2_000 : false),
  });

const refreshOthers = (own: string) =>
  queryClient.invalidateQueries({ predicate: ({ queryKey }) => queryKey[0] !== "me" && queryKey[0] !== own });

export const useToggleSync = () =>
  useMutation({
    mutationFn: async (start: boolean) => {
      const params = { header: await csrfHeader() };
      return unwrap(start ? client.POST("/sync", { params }) : client.DELETE("/sync", { params }));
    },
    onSuccess: (sync) => queryClient.setQueryData(["sync"], sync),
  });

export const useToggleBankSync = (bank_connection_id: string) =>
  useMutation({
    mutationFn: async (start: boolean) => {
      const params = { path: { bank_connection_id }, header: await csrfHeader() };
      const path = "/bank_connections/{bank_connection_id}/sync";
      return unwrap(start ? client.POST(path, { params }) : client.DELETE(path, { params }));
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["bank-connections"] }),
  });

export const useSyncAccount = (account_id: string) =>
  useMutation({
    mutationFn: async () => unwrap(client.POST("/accounts/{account_id}/sync", { params: { path: { account_id }, header: await csrfHeader() } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["account", account_id, "details"] }),
  });

export const useUnlinkAccount = (id: string) =>
  useMutation({
    mutationFn: async () => unwrap(client.DELETE("/accounts/{id}/bank_link", { params: { path: { id }, header: await csrfHeader() } })),
    onSuccess: refreshAll,
  });

export const useAddBankConnection = () =>
  useMutation({
    mutationFn: async (body: NewBankConnection) => unwrap(client.POST("/bank_connections", { params: { header: await csrfHeader() }, body })),
    onSuccess: refreshAll,
  });

export const useSaveBankConnection = (id: string) =>
  useMutation({
    mutationFn: async (body: BankSettings) =>
      unwrap(client.PATCH("/bank_connections/{id}", { params: { path: { id }, header: await csrfHeader() }, body })),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["bank-connections"] }),
  });

export const useDeleteBankConnection = (id: string) =>
  useMutation({
    mutationFn: async () => unwrapEmpty(client.DELETE("/bank_connections/{id}", { params: { path: { id }, header: await csrfHeader() } })),
    onSuccess: refreshAll,
  });

export const useBanks = (id: string, country: string) =>
  useQuery({
    queryKey: ["banks", id, country],
    queryFn: async () => (await unwrap(client.GET("/bank_connections/{id}/banks", { params: { path: { id }, query: { country } } }))).banks,
    enabled: country !== "",
  });

// Leaves for the bank's page. Without a bank it renews access to the connected one.
export const useSignInToBank = (id: string) =>
  useMutation({
    mutationFn: async (body: { bank: string; country: string } | Record<string, never>) =>
      unwrap(client.POST("/bank_connections/{id}/authorize", { params: { path: { id }, header: await csrfHeader() }, body })),
    onSuccess: ({ url }) => window.location.assign(url),
  });

export const useSetUpBankAccounts = (id: string) =>
  useMutation({
    mutationFn: async (body: { sync_start_date?: string | null; accounts: BankChoice[] }) =>
      unwrap(client.POST("/bank_connections/{id}/accounts", { params: { path: { id }, header: await csrfHeader() }, body })),
    onSuccess: refreshAll,
  });
