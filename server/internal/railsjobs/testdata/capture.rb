# Enqueues jobs the way the app does and prints what Sidekiq stored, one JSON
# line per job: {"name", "queue" or "schedule_score", "payload"}. Run by
# server/writecompare/wc.sh capture-jobs against the write-compare Rails,
# whose Redis DB is flushed first. railsjobs_test.go builds the same jobs in
# Go and checks the bytes match.
family = Family.new(id: "0b631e3a-088a-52b3-a227-d61eba1c12fd")
sync = Sync.new(id: "ac4f4264-a8c6-4d10-8245-b09f6a0040d8")

cases = {
  "sync" => -> { SyncJob.perform_later(sync) },
  "sync_kwargs" => -> { SyncJob.perform_later(sync, balances_only: true) },
  "data_cache_clear" => -> { DataCacheClearJob.perform_later(family) },
  "data_cache_clear_zone_locale" => -> {
    Time.use_zone("Europe/Stockholm") { I18n.with_locale(:sv) { DataCacheClearJob.perform_later(family) } }
  },
  "auto_categorize" => -> {
    AutoCategorizeJob.perform_later(family, [ "95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b", "861ad33b-5174-50aa-b7a3-762bdbfafb70" ])
  },
  "exchange_rate_refresh" => -> {
    ExchangeRateBalanceRefreshJob.perform_later([ { from: "EUR", to: "USD", date: Date.new(2026, 12, 1), stored_at: Time.utc(2026, 12, 23, 10, 11, 12, 345678) } ])
  },
  "entry_scheduled_sync" => -> {
    EntryScheduledSyncJob.set(wait_until: Time.utc(2027, 1, 10, 0, 5)).perform_later("95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b", "720db67d-edd7-5941-9160-d7f03e14fdac")
  },
  "auto_match_transfers_wait" => -> { AutoMatchTransfersJob.set(wait: 30.seconds).perform_later(family) },
  "past_run_at" => -> { AutoMatchTransfersJob.set(wait_until: Time.utc(2020, 1, 1)).perform_later(family) },
  "account_logo_backfill_kwargs" => -> { AccountLogoBackfillJob.perform_later(batch_size: 5) },
  "values" => -> {
    ImportMarketDataJob.perform_later(
      { mode: :full, "clear_cache" => false, n: 1.5, nothing: nil },
      { "a" => 1 },
      { "b" => [ 1, "x" ] }.with_indifferent_access,
      Time.zone.local(2026, 12, 23, 10, 0, 0),
      Time.use_zone("Europe/Stockholm") { Time.zone.local(2026, 12, 23, 10, 0, 0) },
      BigDecimal("12.50"), BigDecimal("3"), BigDecimal("-0.001"),
      [ family, nil, true, 7 ],
      "<b>&\u00e5\u2028\u0001\t\"\\/",
      :sym, 10.0, 1e20, 0.1, 2.5e-7, 1234567.0, 1e15, -0.0, 12345678901234567890
    )
  }
}

cases.each do |name, enqueue|
  Sidekiq.redis { |conn| conn.call("FLUSHDB") }
  enqueue.call
  Sidekiq.redis do |conn|
    conn.call("SMEMBERS", "queues").each do |queue|
      conn.call("LRANGE", "queue:#{queue}", 0, -1).each do |payload|
        puts JSON.generate({ name: name, queue: queue, payload: payload })
      end
    end
    conn.call("ZRANGE", "schedule", 0, -1, "WITHSCORES").each do |payload, score|
      puts JSON.generate({ name: name, schedule_score: score.to_f, payload: payload })
    end
  end
end
Sidekiq.redis { |conn| conn.call("FLUSHDB") }
