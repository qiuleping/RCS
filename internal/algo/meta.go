// Package algo 定义 RCS 调度系统四类算法插件的公共契约（RCS-ALG-CT-001）。
//
// 本包只包含跨插件共享的类型、枚举、参数读取工具与宿主侧校验函数，
// 不包含任何具体算法实现。契约与实现不一致时，以实现为准并同步修订契约，
// 不允许只改代码不改文档。
package algo

import "context"

// Kind 插件类别，取值与契约 2.1 一致。
type Kind string

const (
	KindDispatch    Kind = "dispatch"
	KindPathPlanner Kind = "path_planner"
	KindTraffic     Kind = "traffic"
	KindCharging    Kind = "charging"
)

// Meta 插件元信息。注册与降级告警都依赖它。
type Meta struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Kind    Kind   `json:"kind"`
}

// ParamSpec 参数描述，宿主据此生成界面表单并校验（REQ-ALG-001 判据 3、REQ-SYS-006）。
type ParamSpec struct {
	Key       string   `json:"key"`
	Type      string   `json:"type"` // int | float | bool | string | enum
	Default   any      `json:"default"`
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
	Enum      []string `json:"enum,omitempty"`
	Title     string   `json:"title"`
	Unit      string   `json:"unit,omitempty"`
	HotReload bool     `json:"hotReload"`
}

// Plugin 所有插件共有的元信息与参数声明能力。
type Plugin interface {
	Meta() Meta
	Params() []ParamSpec
}

// DispatchPlugin 任务分配（派单）插件，契约第 3 章。
type DispatchPlugin interface {
	Plugin
	Decide(ctx context.Context, in *DispatchInput) (*DispatchOutput, error)
}

// PathPlannerPlugin 路径规划插件，契约第 4 章。
type PathPlannerPlugin interface {
	Plugin
	Plan(ctx context.Context, in *PlanInput) (*PlanOutput, error)
}

// TrafficPlugin 交通管制插件，契约第 5 章。
type TrafficPlugin interface {
	Plugin
	Arbitrate(ctx context.Context, in *TrafficInput) (*TrafficOutput, error)
}

// ChargingPolicyPlugin 充电策略插件，契约第 6 章。
type ChargingPolicyPlugin interface {
	Plugin
	Decide(ctx context.Context, in *ChargingInput) (*ChargingOutput, error)
}
