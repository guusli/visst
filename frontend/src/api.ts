import { QueryClient, keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import createClient from "openapi-fetch";
import type { components, operations, paths } from "./api-schema";

export type Transaction = components["schemas"]["Transaction"];
export type Category = components["schemas"]["Category"];
export type Dashboard = components["schemas"]["Dashboard"];
export type PeriodKey = components["schemas"]["PeriodKey"];
export type DashboardQuery = NonNullable<operations["getDashboard"]["parameters"]["query"]>;
export type TransactionQuery = NonNullable<operations["listTransactions"]["parameters"]["query"]>;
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

export function useSetCategory() {
  const cache = useQueryClient();

  return useMutation({
    mutationFn: async ({ id, categoryId }: { id: string; categoryId: string | null }) => {
      const { csrf_token } = await cache.ensureQueryData(meQuery);
      const { transaction } = await unwrap(
        client.PATCH("/transactions/{id}", {
          params: { path: { id }, header: { "X-CSRF-Token": csrf_token } },
          body: { category_id: categoryId },
        }),
      );
      return transaction;
    },
    onSuccess: (changed) => {
      // The row stays where it is, even if it no longer matches the filters,
      // so the list doesn't jump while someone works through it.
      cache.setQueriesData<TransactionPage>({ queryKey: ["transactions"] }, (page) =>
        page && {
          ...page,
          transactions: page.transactions.map((row) => (row.id === changed.id ? changed : row)),
        },
      );
      cache.invalidateQueries({ queryKey: ["transactions"], refetchType: "none" });
      cache.invalidateQueries({ queryKey: ["dashboard"] });
    },
  });
}
