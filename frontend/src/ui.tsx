import { X } from "lucide-react";
import { type InputHTMLAttributes, type ReactNode, useEffect, useLayoutEffect, useRef, useState } from "react";
import { useSearchParams } from "wouter";
import { type Category, type PeriodKey, useMe } from "./api";
import { CATEGORY_ICONS } from "./icons";

// A highlighted card is dark in both themes.
export function Card({ title, highlighted, children }: { title?: string; highlighted?: boolean; children: ReactNode }) {
  return (
    <section data-theme={highlighted ? "dark" : undefined} className="rounded-3xl bg-container p-4 text-primary sm:p-6">
      {title && <h2 className="mb-4 font-semibold text-xl tracking-tight">{title}</h2>}
      {children}
    </section>
  );
}

export function ErrorMessage({ error, onRetry }: { error: Error; onRetry?: () => void }) {
  return (
    <div role="alert" className="flex items-center justify-between gap-4 rounded-2xl border border-destructive p-3 text-sm">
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

export function CategoryIcon({ icon, color, large }: { icon: string; color: string; large?: boolean }) {
  const Icon = CATEGORY_ICONS[icon as keyof typeof CATEGORY_ICONS] ?? CATEGORY_ICONS.shapes;
  return (
    <span
      className={`flex shrink-0 items-center justify-center ${large ? "size-11 rounded-2xl" : "size-7 rounded-full"}`}
      style={{ color, backgroundColor: `color-mix(in oklab, ${color} 20%, var(--color-container))` }}
    >
      <Icon className={large ? "size-5" : "size-4"} aria-hidden />
    </span>
  );
}

const TILE_COLORS = ["bg-lime", "bg-lilac", "bg-butter", "bg-rose", "bg-sky"];

// The first letter of a name, on a color that stays the same for that name.
export function LetterTile({ name }: { name: string }) {
  const hash = [...name].reduce((total, letter) => (total * 31 + letter.charCodeAt(0)) % 9973, 0);
  return (
    <span
      aria-hidden="true"
      className={`flex size-11 shrink-0 items-center justify-center rounded-2xl font-semibold text-ink ${TILE_COLORS[hash % TILE_COLORS.length]}`}
    >
      {name.slice(0, 1).toUpperCase()}
    </span>
  );
}

// The decimals are smaller and lighter, so the amount reads at a glance.
export function BigMoney({ amount, currency }: { amount: number; currency: string }) {
  return (
    <span className="privacy-sensitive font-semibold tabular-nums tracking-tight">
      {new Intl.NumberFormat(undefined, { style: "currency", currency }).formatToParts(amount).map(({ type, value }, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: a part is only known by its position
        <span key={index} className={type === "decimal" || type === "fraction" ? "font-normal text-[0.6em] opacity-70" : ""}>
          {value}
        </span>
      ))}
    </span>
  );
}

export const pill = (active: boolean) =>
  `rounded-full px-4 py-2 font-medium text-sm focus-ring ${active ? "bg-inverse text-inverse" : "text-secondary hover:bg-surface-hover"}`;

// Categories arrive with each parent followed by its subcategories.
export const categoryLabel = ({ name, parent_id }: Category) => (parent_id ? `\u00A0\u00A0\u00A0${name}` : name);

export function MultiSelect({
  label,
  disabled,
  options,
  selected,
  onChange,
}: {
  label: string;
  disabled?: boolean;
  options: { value: string; label: string }[];
  selected: string[];
  onChange: (selected: string[]) => void;
}) {
  const ref = useRef<HTMLDetailsElement>(null);

  useEffect(() => {
    const close = (event: Event) => {
      const outside = event instanceof KeyboardEvent ? event.key === "Escape" : !ref.current?.contains(event.target as Node);
      if (outside && ref.current?.open) {
        if (event instanceof KeyboardEvent) {
          // Escape closes only this list, not the dialog it may be in.
          event.preventDefault();
          ref.current.querySelector("summary")?.focus();
        }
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
      <summary
        className={`control flex select-none items-center ${disabled ? "pointer-events-none opacity-50" : "cursor-pointer"}`}
        aria-disabled={disabled}
        tabIndex={disabled ? -1 : undefined}
      >
        {label}
        {selected.length > 0 && ` (${selected.length})`}
      </summary>
      <fieldset className="absolute z-20 mt-1 max-h-80 w-64 max-w-[calc(100vw-2rem)] overflow-y-auto rounded-2xl bg-container p-1 shadow-border-lg">
        <legend className="sr-only">{label}</legend>
        {options.map((option) => (
          <label key={option.value} className="flex cursor-pointer items-center gap-2 rounded-xl px-2 py-1.5 text-sm hover:bg-surface-hover">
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

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    // biome-ignore lint/a11y/noLabelWithoutControl: the control is passed in
    <label className="block space-y-1 text-secondary text-xs">
      <span>{label}</span>
      {children}
    </label>
  );
}

// A panel from the right, filling a phone's screen.
export function Drawer({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);

  useLayoutEffect(() => {
    const dialog = ref.current;
    dialog?.showModal();
    return () => dialog?.close();
  }, []);

  const close = () => {
    // Fields save when they lose focus, which closing alone wouldn't cause.
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
    onClose();
  };

  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: Escape closes it too, through onCancel
    <dialog
      ref={ref}
      aria-label={title}
      className="ml-auto h-dvh max-h-none w-full max-w-md overflow-y-auto bg-container text-primary shadow-border-lg backdrop:bg-black/40"
      onCancel={(event) => {
        event.preventDefault();
        close();
      }}
      onClick={(event) => {
        if (event.target === event.currentTarget) close();
      }}
    >
      <div className="min-h-full space-y-4 p-4">
        <div className="flex items-center justify-between gap-4">
          <h2 className="font-medium text-lg">{title}</h2>
          <button type="button" aria-label="Close" className="rounded-2xl p-2 hover:bg-surface-hover focus-ring" onClick={close}>
            <X className="size-5" aria-hidden />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  );
}

export function Toggle({
  label,
  checked,
  disabled,
  onChange,
  children,
}: { label: string; checked: boolean; disabled: boolean; onChange: (checked: boolean) => void; children: ReactNode }) {
  return (
    <label className="flex items-center justify-between gap-4 text-sm has-[:disabled]:opacity-50">
      <span>
        {label}
        <span className="block text-secondary text-xs">{children}</span>
      </span>
      <input type="checkbox" className="size-5 shrink-0" checked={checked} disabled={disabled} onChange={({ target }) => onChange(target.checked)} />
    </label>
  );
}

// Saves on Enter or when it loses focus. An unusable value is put back.
export function SavedInput({
  value,
  onSave,
  ...props
}: Omit<InputHTMLAttributes<HTMLInputElement>, "value"> & { value: string; onSave: (value: string) => void }) {
  return (
    <input
      {...props}
      key={value}
      defaultValue={value}
      className="control w-full disabled:opacity-50"
      onKeyDown={({ key, currentTarget }) => key === "Enter" && currentTarget.blur()}
      onBlur={({ target }) => {
        // checkValidity lets a required field hold only spaces.
        if (!target.checkValidity() || (props.required && !target.value.trim())) target.value = value;
        else if (target.value !== value) onSave(target.value);
      }}
    />
  );
}

export function SavedNotes({ value, disabled, onSave }: { value: string; disabled: boolean; onSave: (value: string) => void }) {
  return (
    <textarea
      key={value}
      rows={4}
      className="control h-auto w-full py-2 disabled:opacity-50"
      defaultValue={value}
      disabled={disabled}
      onBlur={({ target }) => target.value !== value && onSave(target.value)}
    />
  );
}

export const PERIODS: Record<PeriodKey, string> = {
  last_day: "Last day",
  current_week: "Current week",
  last_7_days: "Last 7 days",
  current_month: "Current month",
  last_month: "Last month",
  last_30_days: "Last 30 days",
  last_90_days: "Last 90 days",
  current_year: "Current year",
  last_365_days: "Last 365 days",
  last_5_years: "Last 5 years",
  last_10_years: "Last 10 years",
  all_time: "All time",
};

// The chosen period lives in the address. Without one the API uses the user's default.
export function usePeriod() {
  const [params] = useSearchParams();
  const requested = params.get("period");
  return requested && requested in PERIODS ? (requested as PeriodKey) : undefined;
}

export function PeriodSelect() {
  const [, setParams] = useSearchParams();
  const period = usePeriod();
  const me = useMe();

  return (
    <select
      aria-label="Period"
      className="control"
      value={period ?? me.data?.default_period ?? ""}
      onChange={({ target }) =>
        setParams((current) => {
          const next = new URLSearchParams(current);
          next.set("period", target.value);
          return next;
        })
      }
    >
      {Object.entries(PERIODS).map(([key, label]) => (
        <option key={key} value={key}>
          {label}
        </option>
      ))}
    </select>
  );
}

export function useWidth<TElement extends HTMLElement>() {
  const ref = useRef<TElement>(null);
  const [width, setWidth] = useState(0);

  useLayoutEffect(() => {
    const element = ref.current;
    if (!element) return;
    const observer = new ResizeObserver(() => setWidth(element.clientWidth));
    observer.observe(element);
    setWidth(element.clientWidth);
    return () => observer.disconnect();
  }, []);

  return [ref, width] as const;
}

export function Pages({
  page,
  total_pages,
  total_count,
  noun,
  onChange,
}: { page: number; total_pages: number; total_count: number; noun: string; onChange: (page: number) => void }) {
  if (total_pages < 2) return null;

  return (
    <nav aria-label={`Pages of ${noun}`} className="flex items-center justify-between gap-4 pt-2 text-sm">
      <button type="button" className="control disabled:opacity-50" disabled={page <= 1} onClick={() => onChange(page - 1)}>
        Previous
      </button>
      <span className="text-secondary">
        Page {page} of {total_pages}, {total_count.toLocaleString()} {noun}
      </span>
      <button type="button" className="control disabled:opacity-50" disabled={page >= total_pages} onClick={() => onChange(page + 1)}>
        Next
      </button>
    </nav>
  );
}
