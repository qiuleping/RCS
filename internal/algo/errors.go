package algo

import (
	"errors"
	"fmt"
)

// NoPathError 无解错误。契约 4.5 要求无连通/被封锁/车型不可通行时返回可解释原因。
// Reason 面向用户（中文），Detail 供日志与排查。
type NoPathError struct {
	Reason string
	Detail map[string]string
}

func (e *NoPathError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Detail) == 0 {
		return e.Reason
	}
	return fmt.Sprintf("%s（%v）", e.Reason, e.Detail)
}

// IsNoPath 判断错误是否为无解。
func IsNoPath(err error) bool {
	var target *NoPathError
	return errors.As(err, &target)
}

// InvalidOutputError 插件输出非法。宿主捕获后降级（契约 2.5）。
type InvalidOutputError struct {
	Rule   string // DH-1、PH-2、TH-1、CH-3 ...
	Detail string
}

func (e *InvalidOutputError) Error() string {
	return fmt.Sprintf("非法输出 [%s] %s", e.Rule, e.Detail)
}

func invalid(rule, format string, args ...any) error {
	return &InvalidOutputError{Rule: rule, Detail: fmt.Sprintf(format, args...)}
}
