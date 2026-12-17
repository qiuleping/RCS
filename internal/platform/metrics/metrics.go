package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

type series struct {
	count int64
	sum   float64
	max   float64
}

var (
	mu       sync.Mutex
	counters = map[string]int64{}
	gauges   = map[string]float64{}
	obs      = map[string]*series{}
	started  = time.Now()
)

func Inc(name string) {
	mu.Lock()
	counters[name]++
	mu.Unlock()
}

func Add(name string, delta int64) {
	mu.Lock()
	counters[name] += delta
	mu.Unlock()
}

func Gauge(name string, v float64) {
	mu.Lock()
	gauges[name] = v
	mu.Unlock()
}

// Observe 记录耗时（毫秒）计数/总和/最大值，供 /metrics 输出。
func Observe(name string, d time.Duration) {
	ms := float64(d.Microseconds()) / 1000
	mu.Lock()
	s := obs[name]
	if s == nil {
		s = &series{}
		obs[name] = s
	}
	s.count++
	s.sum += ms
	if ms > s.max {
		s.max = ms
	}
	mu.Unlock()
}

func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		mu.Lock()
		defer mu.Unlock()

		keys := make([]string, 0, len(counters))
		for k := range counters {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(w, "# TYPE %s counter\n%s %d\n", sanitize(k), sanitize(k), counters[k])
		}
		keys = keys[:0]
		for k := range gauges {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(w, "# TYPE %s gauge\n%s %g\n", sanitize(k), sanitize(k), gauges[k])
		}
		keys = keys[:0]
		for k := range obs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			s := obs[k]
			fmt.Fprintf(w, "# TYPE %s_ms summary\n%s_ms_count %d\n%s_ms_sum %g\n%s_ms_max %g\n",
				sanitize(k), sanitize(k), s.count, sanitize(k), s.sum, sanitize(k), s.max)
		}
		fmt.Fprintf(w, "# TYPE rcs_process_uptime_seconds gauge\nrcs_process_uptime_seconds %g\n", time.Since(started).Seconds())
	})
}

func sanitize(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == ':' {
			out = append(out, r)
		} else {
			out = append(out, '_')
		}
	}
	return string(out)
}
