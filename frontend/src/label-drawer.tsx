import { type FormEvent, useState } from "react";
import { type Label, LogoError, useDeleteLabel, useMergeLabels, useSaveLabel } from "./api";
import { CATEGORY_ICONS } from "./icons";
import { type LabelItem, SINGULAR } from "./labels";
import { Drawer, ErrorMessage, Field, categoryLabel } from "./ui";

const COLORS = ["#e99537", "#4da568", "#6471eb", "#db5a54", "#df4e92", "#c44fe9", "#eb5429", "#61c9ea", "#805dee", "#6ad28a"];
// Used for transfers and for no category.
const { "arrow-right-left": _transfer, "circle-dashed": _none, ...PICKABLE_ICONS } = CATEGORY_ICONS as Record<string, (typeof CATEGORY_ICONS)["shapes"]>;

const optionLabel = (item: LabelItem) => ("parent_id" in item ? categoryLabel(item) : item.name);

export function LabelDrawer({ kind, item, items, onClose }: { kind: Label; item?: LabelItem; items: LabelItem[]; onClose: () => void }) {
  const save = useSaveLabel(kind);
  const category = item && "parent_id" in item ? item : undefined;
  const merchant = item && "own" in item ? item : undefined;

  const [name, setName] = useState(item?.name ?? "");
  const [color, setColor] = useState(item?.color ?? COLORS[Math.floor(Math.random() * COLORS.length)] ?? "#6471eb");
  const [icon, setIcon] = useState(category?.icon ?? "");
  const [parentId, setParentId] = useState(category?.parent_id ?? "");
  const [website, setWebsite] = useState(merchant?.website_url ?? "");
  const [logo, setLogo] = useState<File | null>();

  const singular = SINGULAR[kind];
  const fromBank = merchant && !merchant.own;
  // Only two levels, so one with subcategories can't go under another.
  const hasChildren = items.some((other) => "parent_id" in other && other.parent_id === item?.id && item);
  const parents = items.filter((other) => "parent_id" in other && !other.parent_id && other.id !== item?.id);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    save.mutate(
      {
        id: item?.id ?? (save.error instanceof LogoError ? save.error.id : undefined),
        fields: {
          name,
          // One from a bank has no color, and sending it would make it your own.
          ...(!fromBank && { color }),
          ...(kind === "categories" && { parent_id: parentId || null, ...(icon && icon !== category?.icon && { icon }) }),
          ...(kind === "merchants" && { website_url: website.trim() || null }),
        },
        logo,
      },
      { onSuccess: onClose },
    );
  };

  return (
    <Drawer title={item ? `Edit ${singular}` : `New ${singular}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={submit}>
        {save.error && <ErrorMessage error={save.error} />}
        {fromBank && (
          <p className="text-secondary text-sm">This one comes from bank sync or AI. Changing it makes your own copy and moves your transactions to it.</p>
        )}
        <Field label="Name">
          <input className="control w-full" required value={name} onChange={({ target }) => setName(target.value)} />
        </Field>

        {kind === "categories" && !hasChildren && (
          <Field label="Part of">
            <select className="control w-full" value={parentId} onChange={({ target }) => setParentId(target.value)}>
              <option value="">No other category</option>
              {parents.map((parent) => (
                <option key={parent.id} value={parent.id}>
                  {parent.name}
                </option>
              ))}
            </select>
          </Field>
        )}

        {kind === "merchants" && (
          <Field label="Website, used to find a logo">
            <input className="control w-full" placeholder="example.com" value={website} onChange={({ target }) => setWebsite(target.value)} />
          </Field>
        )}

        {kind === "merchants" && !fromBank && (
          <div className="space-y-2">
            <Field label="Logo (JPEG, PNG or WebP, up to 5 MB)">
              <input
                type="file"
                accept="image/jpeg,image/png,image/webp"
                className="block w-full text-primary text-sm"
                onChange={({ target }) => setLogo(target.files?.[0])}
              />
            </Field>
            {merchant?.uploaded_logo && (
              <label className="flex items-center gap-2 text-sm">
                <input type="checkbox" className="size-4" checked={logo === null} onChange={({ target }) => setLogo(target.checked ? null : undefined)} />
                Remove the uploaded logo
              </label>
            )}
          </div>
        )}

        {!fromBank &&
          (parentId ? (
            <p className="text-secondary text-sm">It has the same color as the category it's part of.</p>
          ) : (
            <fieldset>
              <legend className="mb-1 text-secondary text-xs">Color</legend>
              <div className="flex flex-wrap items-center gap-2">
                {COLORS.map((preset) => (
                  <input
                    key={preset}
                    type="radio"
                    name="color"
                    aria-label={preset}
                    checked={color.toLowerCase() === preset}
                    onChange={() => setColor(preset)}
                    className="size-7 cursor-pointer appearance-none rounded-full checked:outline-2 checked:outline-current checked:outline-offset-2 focus-visible:outline-2 focus-visible:outline-(--color-focus-ring) focus-visible:outline-offset-2"
                    style={{ backgroundColor: preset }}
                  />
                ))}
                <input
                  type="color"
                  aria-label="Another color"
                  className="h-7 w-12 cursor-pointer"
                  value={color}
                  onChange={({ target }) => setColor(target.value)}
                />
              </div>
            </fieldset>
          ))}

        {kind === "categories" && (
          <fieldset>
            <legend className="mb-1 text-secondary text-xs">Icon{!icon && " (chosen from the name if you don't pick one)"}</legend>
            <div className="grid max-h-48 grid-cols-8 gap-1 overflow-y-auto rounded-2xl border border-secondary p-2">
              {Object.entries(PICKABLE_ICONS).map(([code, Icon]) => (
                <label
                  key={code}
                  title={code}
                  className="relative flex aspect-square cursor-pointer items-center justify-center rounded-2xl hover:bg-surface-hover has-[:checked]:bg-surface-hover has-[:checked]:outline-2 has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-(--color-focus-ring)"
                >
                  <input type="radio" name="icon" aria-label={code} className="sr-only" checked={icon === code} onChange={() => setIcon(code)} />
                  <Icon className="size-4" aria-hidden />
                </label>
              ))}
            </div>
          </fieldset>
        )}

        <button
          type="submit"
          className="button-bg-primary h-11 w-full rounded-full font-medium text-inverse text-sm focus-ring disabled:opacity-50"
          disabled={save.isPending}
        >
          Save
        </button>
      </form>
      {item && <DeleteForm kind={kind} item={item} others={items.filter(({ id }) => id !== item.id)} hasChildren={hasChildren} onDeleted={onClose} />}
    </Drawer>
  );
}

function DeleteForm({
  kind,
  item,
  others,
  hasChildren,
  onDeleted,
}: { kind: Label; item: LabelItem; others: LabelItem[]; hasChildren: boolean; onDeleted: () => void }) {
  const remove = useDeleteLabel(kind);
  const [replacementId, setReplacementId] = useState("");
  const replacement = others.find(({ id }) => id === replacementId);
  const singular = SINGULAR[kind];

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const consequence = replacement ? `Its transactions get "${replacement.name}" instead.` : `Its transactions are left without this ${singular}.`;
    const children = hasChildren ? " Its subcategories are kept, on their own." : "";
    if (window.confirm(`Delete "${item.name}"? ${consequence}${children} This can't be undone.`)) {
      remove.mutate({ id: item.id, replacement_id: replacementId || undefined }, { onSuccess: onDeleted });
    }
  };

  return (
    <form className="space-y-2 border-secondary border-t pt-4" onSubmit={submit}>
      {remove.error && <ErrorMessage error={remove.error} />}
      {kind !== "merchants" && others.length > 0 && (
        <Field label="When deleting, give its transactions">
          <select className="control w-full" value={replacementId} onChange={({ target }) => setReplacementId(target.value)}>
            <option value="">{`No other ${singular}`}</option>
            {others.map((other) => (
              <option key={other.id} value={other.id}>
                {optionLabel(other)}
              </option>
            ))}
          </select>
        </Field>
      )}
      <button type="submit" className="control w-full text-destructive disabled:opacity-50" disabled={remove.isPending}>
        Delete {singular}
      </button>
    </form>
  );
}

export function MergeDrawer({ kind, items, onClose }: { kind: "categories" | "merchants"; items: LabelItem[]; onClose: () => void }) {
  const merge = useMergeLabels(kind);
  const [targetId, setTargetId] = useState("");
  const [sourceIds, setSourceIds] = useState<string[]>([]);
  const target = items.find(({ id }) => id === targetId);
  const sources = items.filter(({ id }) => sourceIds.includes(id) && id !== targetId);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const names = sources.map(({ name }) => `"${name}"`).join(", ");
    if (window.confirm(`Merge ${names} into "${target?.name}"? Their transactions move, and this can't be undone.`)) {
      merge.mutate({ target_id: targetId, source_ids: sources.map(({ id }) => id) }, { onSuccess: onClose });
    }
  };

  return (
    <Drawer title={`Merge ${kind}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={submit}>
        {merge.error && <ErrorMessage error={merge.error} />}
        <Field label="Keep">
          <select className="control w-full" required value={targetId} onChange={({ target: { value } }) => setTargetId(value)}>
            <option value="">{`Choose a ${SINGULAR[kind]}`}</option>
            {items.map((item) => (
              <option key={item.id} value={item.id}>
                {optionLabel(item)}
              </option>
            ))}
          </select>
        </Field>
        <fieldset>
          <legend className="mb-1 text-secondary text-xs">Merge these into it</legend>
          <div className="max-h-[50dvh] overflow-y-auto rounded-2xl border border-secondary p-1">
            {items
              .filter(({ id }) => id !== targetId)
              .map((item) => (
                <label key={item.id} className="flex cursor-pointer items-center gap-2 rounded-xl px-2 py-1.5 text-sm hover:bg-surface-hover">
                  <input
                    type="checkbox"
                    className="size-4"
                    checked={sourceIds.includes(item.id)}
                    onChange={({ target: { checked } }) => setSourceIds(checked ? [...sourceIds, item.id] : sourceIds.filter((id) => id !== item.id))}
                  />
                  <span className="min-w-0 truncate">{optionLabel(item)}</span>
                </label>
              ))}
          </div>
        </fieldset>
        <button
          type="submit"
          className="button-bg-primary h-11 w-full rounded-full font-medium text-inverse text-sm focus-ring disabled:opacity-50"
          disabled={sources.length === 0 || merge.isPending}
        >
          Merge
        </button>
      </form>
    </Drawer>
  );
}
