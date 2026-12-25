package web

import (
	"fmt"
	"time"
)

// everyDur words how often something runs: "every hour", "every 30 minutes".
func everyDur(d time.Duration) string {
	for _, u := range []struct {
		size time.Duration
		name string
	}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		if d < u.size || d%u.size != 0 {
			continue
		}
		if d == u.size {
			return "every " + u.name
		}
		return fmt.Sprintf("every %d %ss", d/u.size, u.name)
	}
	return "every " + d.String()
}
