package timex

import "time"

// Init 固定进程时区，保证 API 输出 +08:00（api-contract 2.3）。
func Init(zone string) {
	if loc, err := time.LoadLocation(zone); err == nil {
		time.Local = loc
	}
}
