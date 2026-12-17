package config

import (
	"os"
	"strconv"
	"time"
)

// Config 是六个进程共享的环境配置。默认值面向本地单机联调。
type Config struct {
	Env        string
	LogLevel   string
	PGDSN      string
	RedisAddr  string
	RedisPass  string
	RedisDB    int
	JWTSecret  string
	JWTTTL     time.Duration
	RefreshTTL time.Duration

	APIAddr      string
	ExtAddr      string
	SchedAddr    string
	SchedHTTP    string
	VGWAddr      string
	RTAddr       string
	CORSOrigin   string
	ExtMockURL   string
	MQTTURL      string
	MQTTUsername string
	MQTTPassword string
	MQTTClientID string
	MQTTTopic    string
	MQTTInsecure bool
	VDAVersion   string
	VDAManufacturer string
	VGWMode      string
	VGWSimSpeed  float64
	Cycle        time.Duration
	Simulate     bool
	Shard        string
	WorkerEvery  time.Duration
	StreamMaxLen int64
}

func Load() Config {
	return Config{
		Env:        env("RCS_ENV", "dev"),
		LogLevel:   env("RCS_LOG_LEVEL", "info"),
		PGDSN:      env("RCS_PG_DSN", "postgres://rcs:rcs@127.0.0.1:5432/rcs?sslmode=disable"),
		RedisAddr:  env("RCS_REDIS_ADDR", "127.0.0.1:6379"),
		RedisPass:  env("RCS_REDIS_PASSWORD", ""),
		RedisDB:    envInt("RCS_REDIS_DB", 0),
		JWTSecret:  env("RCS_JWT_SECRET", "rcs-dev-secret-change-me"),
		JWTTTL:     envDur("RCS_JWT_TTL", 30*time.Minute),
		RefreshTTL: envDur("RCS_REFRESH_TTL", 168*time.Hour),

		APIAddr:      env("RCS_API_ADDR", ":8080"),
		ExtAddr:      env("RCS_EXT_ADDR", ":8082"),
		SchedAddr:    env("RCS_SCHED_ADDR", ":9090"),
		SchedHTTP:    env("RCS_SCHED_HTTP_ADDR", ":8084"),
		VGWAddr:      env("RCS_VGW_ADDR", ":8083"),
		RTAddr:       env("RCS_RT_ADDR", ":8081"),
		CORSOrigin:   env("RCS_API_CORS_ORIGIN", "http://127.0.0.1:5273"),
		ExtMockURL:   env("RCS_EXT_MOCK_URL", "http://127.0.0.1:8082/mock/external/task-status"),
		MQTTURL:      env("RCS_MQTT_URL", ""),
		MQTTUsername: env("RCS_MQTT_USERNAME", ""),
		MQTTPassword: env("RCS_MQTT_PASSWORD", ""),
		MQTTClientID: env("RCS_MQTT_CLIENT_ID", "rcs-vgw"),
		MQTTTopic:    env("RCS_MQTT_TOPIC_PREFIX", "vda5050/v2"),
		MQTTInsecure: envBool("RCS_MQTT_TLS_INSECURE", false),
		VDAVersion:   env("RCS_VDA5050_VERSION", "2.0.0"),
		VDAManufacturer: env("RCS_VDA5050_MANUFACTURER", "zl"),
		VGWMode:      env("RCS_VGW_MODE", "sim"),
		VGWSimSpeed:  envFloat("RCS_VGW_SIM_SPEED", 6),
		Cycle:        envDur("RCS_SCHED_CYCLE", 100*time.Millisecond),
		Simulate:     envBool("RCS_SCHED_SIMULATE", true),
		Shard:        env("RCS_SCHED_SHARD", "all"),
		WorkerEvery:  envDur("RCS_WORKER_INTERVAL", 2*time.Second),
		StreamMaxLen: int64(envInt("RCS_RT_STREAM_MAXLEN", 200000)),
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envDur(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
