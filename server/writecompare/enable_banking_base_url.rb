# Harness only: mounted into config/initializers of the write-compare Rails
# (wc.sh up-eb), never part of the app. Points Provider::EnableBanking at
# the fake Enable Banking server of cmd/writecompare instead of the real API,
# without changing the app's code. after_initialize runs once the app has
# been eager loaded, so the constant is not defined again after this.
Rails.application.config.after_initialize do
  base_url = ENV["ENABLE_BANKING_BASE_URL"].presence
  next unless base_url

  Provider::EnableBanking.send(:remove_const, :BASE_URL)
  Provider::EnableBanking.const_set(:BASE_URL, base_url.freeze)
  Rails.logger.warn("Enable Banking base URL replaced for the write-compare harness: #{base_url}")
end
