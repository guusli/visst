namespace :sure do
  desc "Convert a database that was used with Sure. Dry run by default; bin/rails sure:convert[1] writes"
  task :convert, [ :write ] => :environment do |_, args|
    write = args[:write] == "1"
    report = SureConversion.new(dry_run: !write).call

    puts write ? "Converted:" : "Dry run, nothing was changed. This would happen:"
    puts "  Nothing to convert" if report.empty?
    report.each { |description, count| puts "  #{description}: #{count}" }

    if write
      Family.find_each(&:sync_later)
      puts "Balances are being recalculated."
    else
      puts "Run bin/rails \"sure:convert[1]\" to do it."
    end
  end
end
