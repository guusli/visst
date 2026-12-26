package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/guusli/visst/server/internal/scheduler"
)

// ScheduleSettings are the Setting fields AutoSyncScheduler and
// MarketDataScheduler read, for Go's scheduler: Rails' settings cache is
// not used, so a change takes effect on the next poll.
func (s *Server) ScheduleSettings(ctx context.Context) (scheduler.Settings, error) {
	settings, err := s.loadRailsSettings(ctx)
	if err != nil {
		return scheduler.Settings{}, err
	}
	return scheduler.Settings{
		AutoSyncEnabled:        settings.boolean("auto_sync_enabled", envFetch("AUTO_SYNC_ENABLED", "1") == "1"),
		AutoSyncTime:           scheduleSetting(settings.str("auto_sync_time", envFetch("AUTO_SYNC_TIME", "02:22"))),
		AutoSyncTimezone:       scheduleSetting(settings.str("auto_sync_timezone", envFetch("AUTO_SYNC_TIMEZONE", "UTC"))),
		MarketDataSyncEnabled:  settings.boolean("market_data_sync_enabled", envFetch("MARKET_DATA_SYNC_ENABLED", "1") == "1"),
		MarketDataSyncTime:     scheduleSetting(settings.str("market_data_sync_time", envFetch("MARKET_DATA_SYNC_TIME", "22:00"))),
		MarketDataSyncTimezone: scheduleSetting(settings.str("market_data_sync_timezone", envFetch("MARKET_DATA_SYNC_TIMEZONE", "UTC"))),
	}, nil
}

func scheduleSetting(value any) *string {
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		text = fmt.Sprint(value)
	}
	return &text
}

// ScheduleZoneName is ActiveSupport::TimeZone[name].tzinfo.name, Etc/UTC
// for a name it does not know, as CronScheduler falls back to UTC.
func ScheduleZoneName(name string) string {
	if iana, ok := railsTimeZones[name]; ok {
		return iana
	}
	if name != "Local" && name != "" && strings.TrimSpace(name) == name {
		if _, err := time.LoadLocation(name); err == nil {
			return name
		}
	}
	return "Etc/UTC"
}
