# Harness only: mounted into config/initializers of the rates Rails
# (wc.sh up-rates), never part of the app. Provider::Frankfurter already
# reads FRANKFURTER_URL, so the app's code points at the fake without a
# change; this refuses to boot without it, so the container can never fall
# back to the real https://api.frankfurter.dev.
Rails.application.config.after_initialize do
  base_url = ENV["FRANKFURTER_URL"].presence
  raise "FRANKFURTER_URL must point at the fake Frankfurter in this container" unless base_url&.include?("/rails")

  Rails.logger.warn("Frankfurter base URL replaced for the write-compare harness: #{base_url}")
end
