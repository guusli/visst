import { QueryClient, keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import createClient from "openapi-fetch";
import type { components, operations, paths } from "./api-schema";

export type Transaction = components["schemas"]["Transaction"];
export type Category = components["schemas"]["Category"];
export type Dashboard = components["schemas"]["Dashboard"];
export type PeriodKey = components["schemas"]["PeriodKey"];
export type DashboardQuery = NonNullable<operations["getDashboard"]["parameters"]["query"]>;
export type TransactionQuery = NonNullable<operations["listTransactions"]["parameters"]["query"]>;
export type TransactionChanges = operations["updateTransaction"]["requestBody"]["content"]["application/json"];
export type BulkChanges = operations["bulkUpdateTransactions"]["requestBody"]["content"]["application/json"];
export type TransactionDetails = components["schemas"]["TransactionDetails"];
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
    window.location.assign("/sessions/new");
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

export const useAccounts = () =>
  useQuery({ queryKey: ["accounts"], queryFn: async () => (await unwrap(client.GET("/accounts"))).accounts });

export const useCategories = () =>
  useQuery({ queryKey: ["categories"], queryFn: async () => (await unwrap(client.GET("/categories"))).categories });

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

export const useMerchants = () =>
  useQuery({ queryKey: ["merchants"], queryFn: async () => (await unwrap(client.GET("/merchants"))).merchants });

export const useTags = () => useQuery({ queryKey: ["tags"], queryFn: async () => (await unwrap(client.GET("/tags"))).tags });

export const useTransaction = (id: string) =>
  useQuery({
    queryKey: ["transaction", id],
    queryFn: () => unwrap(client.GET("/transactions/{id}", { params: { path: { id } } })),
  });

const csrfHeader = async () => ({ "X-CSRF-Token": (await queryClient.ensureQueryData(meQuery)).csrf_token });

const refreshLists = () =>
  Promise.all(["transactions", "dashboard", "accounts"].map((key) => queryClient.invalidateQueries({ queryKey: [key] })));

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
      queryClient.invalidateQueries({ queryKey: ["dashboard"] });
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
