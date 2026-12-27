package scheduler

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/guusli/visst/server/internal/jobs"
)

// Entry is one scheduled job.
type Entry struct {
	Name  string
	Cron  *Cron
	Class string
	Args  any
	// UniqueUntilExecuted means no
	// second job of the class while one is queued or running.
	UniqueUntilExecuted bool
}

// The names of the entries the server settings time.
const (
	AutoSyncName   = "sync_all_accounts"
	MarketDataName = "import_market_data"
)

var staticLines = []struct {
	name, cron, class string
	unique            bool
}{
	{"clean_syncs", "0 * * * *", jobs.CleanSyncs, false},
	{"sync_scheduled_items", "*/15 * * * *", jobs.SyncScheduledItems, true},
	{"clean_data", "0 3 * * *", jobs.CleanData, false},
	{"clean_debug_log_entries", "30 3 * * *", jobs.CleanDebugLog, false},
	{"clean_sessions", "15 4 * * *", jobs.CleanSessions, false},
}

func staticEntries() ([]Entry, error) {
	entries := make([]Entry, 0, len(staticLines))
	for _, line := range staticLines {
		cron, err := ParseCron(line.cron)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{Name: line.name, Cron: cron, Class: line.class, UniqueUntilExecuted: line.unique})
	}
	return entries, nil
}

// Settings are the server settings that time the daily jobs. A nil time or
// zone means the default.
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

// Entries are the maintenance jobs, then the daily ones that are enabled.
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
		entries = append(entries, Entry{Name: AutoSyncName, Cron: cron, Class: jobs.SyncAll, UniqueUntilExecuted: true})
	}
	if settings.MarketDataSyncEnabled {
		cron, err := dailyCron(settings.MarketDataSyncTime, settings.MarketDataSyncTimezone, "22:00", "1-5", zoneName)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{
			Name: MarketDataName, Cron: cron, Class: jobs.ImportMarketData,
			Args: jobs.ImportMarketDataArgs{Mode: "full"},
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
	if !ValidSyncTime(timeString) {
		timeString = defaultTime
	}
	hourPart, minutePart, _ := strings.Cut(timeString, ":")
	zone := "UTC"
	if zoneSetting != nil {
		zone = *zoneSetting
	}
	return ParseCron(fmt.Sprintf("%d %d * * %s %s", rubyToI(minutePart), rubyToI(hourPart), weekdays, zoneName(zone)))
}

// ValidSyncTime is whether the value is a time of day, HH:MM.
func ValidSyncTime(value string) bool {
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
