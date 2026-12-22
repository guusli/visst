class Balance::BaseCalculator
  attr_reader :account

  def initialize(account)
    @account = account
  end

  def calculate
    raise NotImplementedError, "Subclasses must implement this method"
  end

  # The earliest date balances should be materialized for.
  #
  # Normally this is the opening anchor date, which our system keeps at or
  # before the oldest entry. But an entry (most commonly a backfilled
  # reconciliation Valuation) can be created with a date EARLIER than the
  # opening anchor — the reconciliation path does not move the anchor back.
  # When that happens the anchor date alone would clip all pre-anchor entries
  # out of the balance series (they'd be stored but never materialized into
  # Balance rows, leaving the net-worth chart empty before the anchor).
  #
  # Bounding on min(opening_anchor_date, oldest_entry_date) ensures those
  # earlier entries are included. The opening anchor and any reconciliation
  # still reset the absolute balance on their own dates via the
  # valuation-override path, so extending the window backward is safe.
  #
  # Public so Balance::Materializer can use the same lower bound when deciding
  # which balances to preserve during an incremental purge.
  #
  # Memoized: this is read multiple times per sync (calc bound + both purge
  # branches) and the underlying MIN(date) is a non-trivial scan on accounts
  # with large entry histories. Calculator instances are per-sync, so there is
  # no staleness concern.
  # Clamped at Date.current: when an account's only entries are scheduled
  # (future-dated) and it has no opening anchor yet, Account#opening_anchor_date
  # falls back to (oldest entry date - 1 day), which can itself land in the
  # future. Without the clamp, calc_start_date would exceed calc_end_date
  # (which never extends past today -- see Balance::ForwardCalculator) and the
  # calculation would silently produce zero balance rows instead of a
  # Date.current baseline.
  def calculation_start_date
    @calculation_start_date ||= [ account.opening_anchor_date, account.entries.excluding_pending.minimum(:date), Date.current ].compact.min
  end

  private
    def sync_cache
      @sync_cache ||= Balance::SyncCache.new(account)
    end

    def non_cash?
      account.balance_type == :non_cash
    end

    # An account tracks one component: a loan's balance is all non-cash, every
    # other account's is all cash.
    def derive_cash_balance_on_date_from_total(total_balance:)
      non_cash? ? 0 : total_balance
    end

    def cash_adjustments_for_date(start_cash, end_cash, net_cash_flows)
      return 0 if non_cash?

      end_cash - start_cash - net_cash_flows
    end

    def non_cash_adjustments_for_date(start_non_cash, end_non_cash, non_cash_flows)
      return 0 unless non_cash?

      end_non_cash - start_non_cash - non_cash_flows
    end

    # Keeps asset/liability flow sign conventions centralized for persisted balances.
    def flows_factor
      account.classification == "asset" ? 1 : -1
    end

    def flows_for_date(date)
      inflows, outflows = sync_cache.get_entries(date).map(&:amount).partition(&:negative?)
      inflows = inflows.sum.abs
      outflows = outflows.sum

      {
        cash_inflows: non_cash? ? 0 : inflows,
        cash_outflows: non_cash? ? 0 : outflows,
        non_cash_inflows: non_cash? ? inflows : 0,
        non_cash_outflows: non_cash? ? outflows : 0
      }
    end

    def derive_cash_balance(cash_balance, date)
      return 0 if non_cash?

      cash_balance + signed_entry_flows(sync_cache.get_entries(date))
    end

    def derive_non_cash_balance(non_cash_balance, date)
      return non_cash_balance unless non_cash?

      non_cash_balance + signed_entry_flows(sync_cache.get_entries(date))
    end

    def signed_entry_flows(entries)
      raise NotImplementedError, "Directional calculators must implement this method"
    end

    def build_balance(date:, **args)
      Balance::BalanceData.new(
        account: account,
        date: date,
        currency: account.currency,
        balance: args[:balance],
        cash_balance: args[:cash_balance],
        start_cash_balance: args[:start_cash_balance] || 0,
        start_non_cash_balance: args[:start_non_cash_balance] || 0,
        cash_inflows: args[:cash_inflows] || 0,
        cash_outflows: args[:cash_outflows] || 0,
        non_cash_inflows: args[:non_cash_inflows] || 0,
        non_cash_outflows: args[:non_cash_outflows] || 0,
        cash_adjustments: args[:cash_adjustments] || 0,
        non_cash_adjustments: args[:non_cash_adjustments] || 0,
        flows_factor: flows_factor
      )
    end
end
