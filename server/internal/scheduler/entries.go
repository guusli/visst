package scheduler

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/guusli/visst/server/internal/railsjobs"
)

// Entry is one sidekiq-cron job Go runs instead: Name is its sidekiq-cron
// name, Args perform_later's arguments.
type Entry struct {
	Name  string
	Cron  *Cron
	Class string
	Queue string
	Args  []any
	// UniqueUntilExecuted is sidekiq-unique-jobs' lock: :until_executed: no
	// second job of the class while one is queued or running.
	UniqueUntilExecuted bool
}

// The sidekiq-cron names of the Settings-driven entries.
const (
	AutoSyncName   = "sync_all_accounts"
	MarketDataName = "import_market_data"
)

// staticLines is config/schedule.yml without backfill_account_logos, which
// stays on sidekiq-cron (AccountLogoBackfillJob runs in Rails).
var staticLines = []struct {
	name, cron, class string
	unique            bool
}{
	{"clean_syncs", "0 * * * *", "SyncCleanerJob", false},
	{"sync_scheduled_items", "*/15 * * * *", "SyncScheduledItemsJob", true},
	{"clean_data", "0 3 * * *", "DataCleanerJob", false},
	{"clean_debug_log_entries", "30 3 * * *", "DebugLogCleanupJob", false},
	{"clean_sessions", "15 4 * * *", "SessionCleanerJob", false},
}

// OwnedNames are the sidekiq-cron jobs Go takes over: their entries are
// disabled in sidekiq-cron while Go runs them.
func OwnedNames() []string {
	names := make([]string, 0, len(staticLines)+2)
	for _, line := range staticLines {
		names = append(names, line.name)
	}
	return append(names, AutoSyncName, MarketDataName)
}

func staticEntries() ([]Entry, error) {
	entries := make([]Entry, 0, len(staticLines))
	for _, line := range staticLines {
		cron, err := ParseCron(line.cron)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{Name: line.name, Cron: cron, Class: line.class, Queue: "scheduled", UniqueUntilExecuted: line.unique})
	}
	return entries, nil
}

// Settings are what AutoSyncScheduler and MarketDataScheduler read: the
// Setting fields, their environment defaults applied. A nil time or zone is
// one Setting returns nil for.
type Settings struct {
	AutoSyncEnabled        bool
	AutoSyncTime           *string
	AutoSyncTimezone       *string
	MarketDataSyncEnabled  bool
	MarketDataSyncTime     *string
	MarketDataSyncTimezone *string
}

// ZoneName resolves a Setting's zone as ActiveSupport::TimeZone[name]
// (UTC when unknown) and gives its tzinfo name.
type ZoneName func(name string) string

// Entries are the entries Go schedules: the static ones, then the
// Settings-driven ones that are enabled (a disabled one has no
// sidekiq-cron job: CronScheduler#remove_job).
func Entries(settings Settings, zoneName ZoneName) ([]Entry, error) {
	entries, err := staticEntries()
	if err != nil {
		return nil, err
	}
	if settings.AutoSyncEnabled {
		cron, err := dailyCron(settings.AutoSyncTime, settings.AutoSyncTimezone, "02:22", "*", zoneName)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{Name: AutoSyncName, Cron: cron, Class: "SyncAllJob", Queue: "scheduled", UniqueUntilExecuted: true})
	}
	if settings.MarketDataSyncEnabled {
		cron, err := dailyCron(settings.MarketDataSyncTime, settings.MarketDataSyncTimezone, "22:00", "1-5", zoneName)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{
			Name: MarketDataName, Cron: cron, Class: "ImportMarketDataJob", Queue: "scheduled",
			Args: []any{railsjobs.Hash{
				{Key: "mode", Value: "full", StringKey: true},
				{Key: "clear_cache", Value: false, StringKey: true},
			}},
		})
	}
	return entries, nil
}

// Setting::AUTO_SYNC_TIME_FORMAT.
var syncTimeFormat = regexp.MustCompile(`\A([01]?\d|2[0-3]):([0-5]\d)\z`)

// dailyCron is CronScheduler#upsert_job's cron line: the time (the default
// when it is not a valid HH:MM), in the zone, on the weekdays.
func dailyCron(timeSetting, zoneSetting *string, defaultTime, weekdays string, zoneName ZoneName) (*Cron, error) {
	timeString := defaultTime
	if timeSetting != nil {
		timeString = *timeSetting
	}
	if !validSyncTime(timeString) {
		timeString = defaultTime
	}
	hourPart, minutePart, _ := strings.Cut(timeString, ":")
	zone := "UTC"
	if zoneSetting != nil {
		zone = *zoneSetting
	}
	return ParseCron(fmt.Sprintf("%d %d * * %s %s", rubyToI(minutePart), rubyToI(hourPart), weekdays, zoneName(zone)))
}

// validSyncTime is Setting.valid_auto_sync_time?.
func validSyncTime(value string) bool {
	return strings.TrimSpace(value) != "" && syncTimeFormat.MatchString(strings.TrimSpace(value))
}

// rubyToI is String#to_i for the digits of a time.
func rubyToI(s string) int {
	s = strings.TrimLeft(s, " \t\n\v\f\r")
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}
