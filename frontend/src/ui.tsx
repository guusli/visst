import { type ReactNode, useEffect, useRef } from "react";
import type { Category } from "./api";
import { CATEGORY_ICONS } from "./icons";

export function Card({ title, children }: { title?: string; children: ReactNode }) {
  return (
    <section className="rounded-xl bg-container p-4 shadow-border-xs">
      {title && <h2 className="mb-4 font-medium text-lg">{title}</h2>}
      {children}
    </section>
  );
}

export function ErrorMessage({ error, onRetry }: { error: Error; onRetry?: () => void }) {
  return (
    <div role="alert" className="flex items-center justify-between gap-4 rounded-lg border border-destructive p-3 text-sm">
      {error.message}
      {onRetry && (
        <button type="button" className="font-medium underline" onClick={onRetry}>
          Try again
        </button>
      )}
    </div>
  );
}

export function Message({ children }: { children: ReactNode }) {
  return <p className="py-12 text-center text-secondary text-sm">{children}</p>;
}

export function CategoryIcon({ icon, color }: { icon: string; color: string }) {
  const Icon = CATEGORY_ICONS[icon as keyof typeof CATEGORY_ICONS] ?? CATEGORY_ICONS.shapes;
  return (
    <span
      className="flex size-7 shrink-0 items-center justify-center rounded-full"
      style={{ color, backgroundColor: `color-mix(in oklab, ${color} 10%, transparent)` }}
    >
      <Icon className="size-4" aria-hidden />
    </span>
  );
}

// Categories arrive with each parent followed by its subcategories.
export const categoryLabel = ({ name, parent_id }: Category) => (parent_id ? `\u00A0\u00A0\u00A0${name}` : name);

export function MultiSelect({
  label,
  options,
  selected,
  onChange,
}: {
  label: string;
  options: { value: string; label: string }[];
  selected: string[];
  onChange: (selected: string[]) => void;
}) {
  const ref = useRef<HTMLDetailsElement>(null);

  useEffect(() => {
    const close = (event: Event) => {
      const outside = event instanceof KeyboardEvent ? event.key === "Escape" : !ref.current?.contains(event.target as Node);
      if (outside && ref.current?.open) {
        if (event instanceof KeyboardEvent) ref.current.querySelector("summary")?.focus();
        ref.current.open = false;
      }
    };
    document.addEventListener("pointerdown", close);
    document.addEventListener("keydown", close);
    return () => {
      document.removeEventListener("pointerdown", close);
      document.removeEventListener("keydown", close);
    };
  }, []);

  return (
    <details ref={ref} className="relative">
      <summary className="control flex cursor-pointer select-none items-center">
        {label}
        {selected.length > 0 && ` (${selected.length})`}
      </summary>
      <fieldset className="absolute z-20 mt-1 max-h-80 w-64 max-w-[calc(100vw-2rem)] overflow-y-auto rounded-lg bg-container p-1 shadow-border-lg">
        <legend className="sr-only">{label}</legend>
        {options.map((option) => (
          <label key={option.value} className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-surface-hover">
            <input
              type="checkbox"
              className="size-4 shrink-0"
              checked={selected.includes(option.value)}
              onChange={({ target }) =>
                onChange(target.checked ? [...selected, option.value] : selected.filter((value) => value !== option.value))
              }
            />
            <span className="truncate">{option.label}</span>
          </label>
        ))}
      </fieldset>
    </details>
  );
}
