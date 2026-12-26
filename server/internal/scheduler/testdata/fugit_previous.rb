# Regenerates fugit_previous.txt.gz from fugit, as sidekiq-cron computes
# last_time: "cron|now|previous_time(now)" per line.
#   docker exec -i <rails container> sh -c 'cat > /tmp/gen.rb' < fugit_previous.rb
#   docker exec <rails container> bin/rails runner /tmp/gen.rb | grep '|' | gzip -9 > fugit_previous.txt.gz
crons = [
  "0 * * * *", "*/15 * * * *", "0 3 * * *", "30 3 * * *", "15 4 * * *",
  "22 2 * * * Etc/UTC", "30 2 * * * Europe/Stockholm", "0 3 * * * Europe/Stockholm", "59 1 * * * Europe/Stockholm",
  "30 1 * * * America/New_York", "0 22 * * 1-5 America/New_York", "0 22 * * 1-5 Etc/UTC",
  "45 23 * * * Asia/Kolkata", "15 0 * * 1-5 Pacific/Chatham", "0 2 * * * Australia/Sydney", "0 0 * * * Pacific/Auckland"
]
instants = []
# around DST changes 2026 (and some ordinary times)
bases = ["2026-03-29T00:00:00Z", "2026-10-25T00:00:00Z", "2026-03-08T05:00:00Z", "2026-11-01T04:00:00Z",
         "2026-04-05T14:00:00Z", "2026-10-04T14:00:00Z", "2026-12-26T21:37:12Z", "2027-01-01T00:00:00Z", "2026-06-15T12:00:00Z"]
bases.each do |b|
  t0 = Time.parse(b).utc
  (0..(6*12)).each { |i| instants << t0 + i * 600 + 7 }
  instants << t0
end
lines = []
crons.each do |c|
  cron = Fugit.do_parse_cronish(c)
  instants.each do |t|
    lines << "#{c}|#{t.utc.iso8601}|#{cron.previous_time(t).utc.iso8601}"
  end
  # exact tick instants
  instants.first(3).each { |t| p = cron.previous_time(t).utc; lines << "#{c}|#{p.iso8601}|#{cron.previous_time(p).utc.iso8601}" }
end
puts lines
