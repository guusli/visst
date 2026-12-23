import { FileText, Image, Trash2 } from "lucide-react";
import { type TransactionDetails, attachmentUrl, useAttach, useDeleteAttachment } from "./api";
import { ErrorMessage } from "./ui";

const MAX_FILES = 10;
const TYPES = "image/jpeg,image/png,image/gif,image/webp,application/pdf";

const fileSize = (bytes: number) => (bytes < 1_000_000 ? `${Math.max(1, Math.round(bytes / 1000))} kB` : `${(bytes / 1_000_000).toFixed(1)} MB`);

export function Attachments({
  transactionId,
  details: { attachments, can_attach, can_delete_attachments },
}: { transactionId: string; details: TransactionDetails["details"] }) {
  const attach = useAttach(transactionId);
  const remove = useDeleteAttachment(transactionId);
  const canAdd = can_attach && attachments.length < MAX_FILES;
  if (attachments.length === 0 && !canAdd) return null;

  return (
    <section className="space-y-2 text-sm">
      <h3 className="text-secondary text-xs">Attachments</h3>
      {attach.error && <ErrorMessage error={attach.error} />}
      {remove.error && <ErrorMessage error={remove.error} />}
      {attachments.length > 0 && (
        <ul className="divide-y divide-subdued rounded-2xl border border-secondary px-3">
          {attachments.map(({ id, filename, content_type, byte_size }) => {
            const Icon = content_type.startsWith("image/") ? Image : FileText;
            return (
              <li key={id} className="flex items-center gap-3 py-2">
                <Icon className="size-4 shrink-0 text-secondary" aria-hidden />
                <a href={attachmentUrl(transactionId, id)} target="_blank" rel="noreferrer" className="min-w-0 flex-1 truncate underline focus-ring">
                  {filename}
                </a>
                <span className="shrink-0 text-secondary text-xs">{fileSize(byte_size)}</span>
                <a href={`${attachmentUrl(transactionId, id)}?download=true`} aria-label={`Download ${filename}`} className="text-secondary text-xs underline focus-ring">
                  Download
                </a>
                {can_delete_attachments && (
                  <button
                    type="button"
                    aria-label={`Delete ${filename}`}
                    className="rounded-2xl p-1.5 text-destructive hover:bg-surface-hover focus-ring disabled:opacity-50"
                    disabled={remove.isPending}
                    onClick={() => window.confirm(`Delete "${filename}"? This can't be undone.`) && remove.mutate(id)}
                  >
                    <Trash2 className="size-4" aria-hidden />
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {canAdd && (
        <label
          className={`control flex w-full items-center justify-center has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-(--color-focus-ring) ${attach.isPending ? "opacity-50" : "cursor-pointer"}`}
        >
          {attach.isPending ? "Uploading…" : "Add images or PDFs"}
          <input
            type="file"
            multiple
            accept={TYPES}
            className="sr-only"
            disabled={attach.isPending}
            onChange={({ target }) => {
              if (target.files?.length) attach.mutate([...target.files]);
              // So the same file can be picked again after an error.
              target.value = "";
            }}
          />
        </label>
      )}
    </section>
  );
}
