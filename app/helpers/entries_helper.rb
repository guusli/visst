module EntriesHelper
  # Hidden fields that carry the row context through a drawer's forms.
  # `id: nil` keeps the ids off the DOM: a drawer can mount several forms at
  # once, and duplicated context-field ids would be invalid.
  def row_context_fields(view_ctx: @view_ctx, is_filtered: @is_filtered)
    safe_join([
      hidden_field_tag(:view_ctx, view_ctx || "global", id: nil),
      hidden_field_tag(:is_filtered, is_filtered ? "1" : "0", id: nil)
    ])
  end

  # Drops the inflow leg of transfers whose both legs are listed, keeping the
  # original order.
  def dedupe_transfer_entries(entries)
    # For a more intuitive UX, we do not want to show the same transfer twice
    # in the list. We count occurrences by transfer id first (without
    # reordering the entries) so we only need to decide, per entry, whether
    # it's the inflow side of a transfer that appears more than once.
    transfer_counts = entries.filter_map do |entry|
      entry.entryable.transfer&.id if entry.entryable_type == "Transaction"
    end.tally

    entries.reject do |entry|
      entry.entryable_type == "Transaction" &&
        transfer_counts[entry.entryable.transfer&.id].to_i > 1 &&
        entry.entryable.transfer_as_inflow.present?
    end
  end

  # Groups entries by date (newest first) after transfer dedup, yielding each
  # day's entries for rendering inside an entry-group section.
  def entries_by_date(entries, totals: false)
    deduped_entries = dedupe_transfer_entries(entries)

    deduped_entries.group_by(&:date).sort.reverse_each.map do |date, grouped_entries|
      content = capture do
        yield grouped_entries
      end

      next if content.blank?

      render partial: "entries/entry_group", locals: { date:, entries: grouped_entries, content:, totals: }
    end.compact.join.html_safe
  end

  def entry_name_detailed(entry)
    [
      entry.date,
      format_money(entry.amount_money),
      entry.account.name,
      entry.name
    ].join(" • ")
  end
end
