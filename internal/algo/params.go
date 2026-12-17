package algo

import (
	"encoding/json"
	"strconv"
)

// 参数读取工具（数据/工具层）。插件只从 Input.Params 读取热生效参数，
// 不自行访问配置中心；非法值回退默认值，参数范围由宿主校验并拒绝越界。

// FloatParam 读取浮点参数，支持 int/float/json.Number/字符串数字。
func FloatParam(params map[string]any, key string, def float64) float64 {
	v, ok := params[key]
	if !ok {
		return def
	}
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int32:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(x, 64); err == nil {
			return f
		}
	}
	return def
}

// IntParam 读取整型参数。
func IntParam(params map[string]any, key string, def int) int {
	if v, ok := params[key]; ok {
		switch x := v.(type) {
		case int:
			return x
		case int32:
			return int(x)
		case int64:
			return int(x)
		case float64:
			return int(x)
		case json.Number:
			if n, err := x.Int64(); err == nil {
				return int(n)
			}
		case string:
			if n, err := strconv.Atoi(x); err == nil {
				return n
			}
		}
	}
	return def
}

// BoolParam 读取布尔参数。
func BoolParam(params map[string]any, key string, def bool) bool {
	if v, ok := params[key]; ok {
		switch x := v.(type) {
		case bool:
			return x
		case string:
			if b, err := strconv.ParseBool(x); err == nil {
				return b
			}
		}
	}
	return def
}

// StringParam 读取字符串参数。
func StringParam(params map[string]any, key string, def string) string {
	if v, ok := params[key]; ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return def
}

// Float64 生成 ParamSpec 的 Min/Max 指针。
func Float64(v float64) *float64 { return &v }

// ClampFloat 把值限制在 [lo, hi]。
func ClampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ClampInt 把值限制在 [lo, hi]。
func ClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
