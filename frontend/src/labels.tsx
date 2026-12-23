import { useState } from "react";
import { Link } from "wouter";
import {
  type Category,
  type Label,
  type Merchant,
  type Tag,
  useAddDefaultCategories,
  useCategories,
  useCategoriesLocked,
  useMe,
  useMerchants,
  useRemovedMerchantIds,
  useTags,
} from "./api";
import { LabelDrawer, MergeDrawer } from "./label-drawer";
import { Card, CategoryIcon, ErrorMessage, Message } from "./ui";

export type LabelItem = Category | Tag | Merchant;
export const SINGULAR = { categories: "category", tags: "tag", merchants: "merchant" } as const;

const navLink = (active: boolean) => `rounded-lg px-3 py-1.5 text-sm focus-ring ${active ? "bg-container font-medium shadow-border-xs" : "text-secondary hover:bg-surface-hover"}`;

// What transactions are sorted with: one page each, with the same list and form.
export function LabelsPage({ kind }: { kind: Label }) {
  const queries = { categories: useCategories(), tags: useTags(), merchants: useMerchants() };
  const { data, error, refetch } = queries[kind];
  const removedIds = useRemovedMerchantIds();
  const locked = useCategoriesLocked() && kind === "categories";
  const canEdit = (useMe().data?.role ?? "guest") !== "guest";
  const addDefaults = useAddDefaultCategories();
  const [search, setSearch] = useState("");
  const [open, setOpen] = useState<LabelItem | "new" | "merge" | null>(null);

  const items: LabelItem[] = data ?? [];
  const found = items.filter(({ name }) => name.toLowerCase().includes(search.trim().toLowerCase()));
  const groups =
    kind === "merchants"
      ? [
          { title: "Your own", items: found.filter((item) => "own" in item && item.own) },
          { title: "From bank sync and AI", items: found.filter((item) => "own" in item && !item.own && !removedIds.includes(item.id)) },
          { title: "Recently removed", note: "Can still be picked for a transaction, which brings them back.", items: found.filter(({ id }) => removedIds.includes(id)) },
        ]
      : [{ items: found }];

  return (
    <div className="space-y-4">
      <title>{`${kind.charAt(0).toUpperCase()}${kind.slice(1)} | visst`}</title>
      <h1 className="sr-only">{kind}</h1>
      <div className="flex flex-wrap items-center gap-2">
        <nav aria-label="Lists" className="mr-auto flex w-full gap-1 sm:w-auto">
          <Link href="/categories" className={navLink}>
            Categories
          </Link>
          <Link href="/tags" className={navLink}>
            Tags
          </Link>
          <Link href="/merchants" className={navLink}>
            Merchants
          </Link>
        </nav>
        {canEdit && kind !== "tags" && items.length > 1 && (
          <button type="button" className="control" onClick={() => setOpen("merge")}>
            Merge
          </button>
        )}
        {canEdit && !locked && (
          <button type="button" className="control" onClick={() => setOpen("new")}>
            New {SINGULAR[kind]}
          </button>
        )}
      </div>

      {locked && <p className="text-secondary text-sm">Adding categories is locked. An admin can unlock it in the full app.</p>}
      {items.length > 10 && (
        <input
          type="search"
          aria-label="Search"
          placeholder="Search"
          className="control w-full sm:w-56"
          value={search}
          onChange={({ target }) => setSearch(target.value)}
        />
      )}
      {addDefaults.error && <ErrorMessage error={addDefaults.error} />}
      {error && <ErrorMessage error={error} onRetry={refetch} />}
      {!data && !error && <Message>Loading…</Message>}
      {data && found.length === 0 && (
        <Card>
          <Message>{items.length > 0 ? "Nothing matches." : `No ${kind} yet.`}</Message>
          {kind === "categories" && items.length === 0 && canEdit && !locked && (
            <div className="flex justify-center pb-4">
              <button type="button" className="control disabled:opacity-50" disabled={addDefaults.isPending} onClick={() => addDefaults.mutate()}>
                Add the usual categories
              </button>
            </div>
          )}
        </Card>
      )}

      {groups.map(
        ({ title, note, items: group }: { title?: string; note?: string; items: LabelItem[] }) =>
          group.length > 0 && (
            <Card key={title ?? kind} title={title}>
              {note && <p className="mb-2 text-secondary text-sm">{note}</p>}
              <ul>
                {group.map((item) => (
                  <li key={item.id} className={"parent_id" in item && item.parent_id && !search ? "pl-8" : ""}>
                    {canEdit && !removedIds.includes(item.id) ? (
                      <button
                        type="button"
                        className="flex w-full items-center gap-3 rounded-lg px-2 py-2 text-left hover:bg-surface-hover focus-ring"
                        onClick={() => setOpen(item)}
                      >
                        <LabelName item={item} />
                      </button>
                    ) : (
                      <div className="flex items-center gap-3 px-2 py-2">
                        <LabelName item={item} />
                      </div>
                    )}
                  </li>
                ))}
              </ul>
            </Card>
          ),
      )}

      {open === "merge" && kind !== "tags" && (
        <MergeDrawer kind={kind} items={items.filter(({ id }) => !removedIds.includes(id))} onClose={() => setOpen(null)} />
      )}
      {open && open !== "merge" && <LabelDrawer kind={kind} item={open === "new" ? undefined : open} items={items} onClose={() => setOpen(null)} />}
    </div>
  );
}

function LabelName({ item }: { item: LabelItem }) {
  return (
    <>
      {"icon" in item && <CategoryIcon icon={item.icon} color={item.color} />}
      {"logo_url" in item && item.logo_url && (
        <img src={item.logo_url} alt="" loading="lazy" className="size-7 shrink-0 rounded-full border border-secondary" />
      )}
      {!("icon" in item) && !("logo_url" in item && item.logo_url) && (
        <span className="mx-1.5 size-4 shrink-0 rounded-full" style={{ backgroundColor: item.color ?? "var(--color-gray-400)" }} />
      )}
      <span className="min-w-0 truncate text-sm">{item.name}</span>
    </>
  );
}
