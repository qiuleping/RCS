package algo

import "testing"

type stubPlugin struct{ name string }

func (p *stubPlugin) Meta() Meta          { return Meta{Name: p.name, Version: "test", Kind: KindDispatch} }
func (p *stubPlugin) Params() []ParamSpec { return nil }

// TestRegisterRejectsInvalid 覆盖 algorithm-contracts 7.3 / G-34：注册期校验 nil 与零值实例。
func TestRegisterRejectsInvalid(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(nil); err == nil {
		t.Fatal("nil 插件应被拒绝")
	}
	var typedNil *stubPlugin
	if err := r.Register(typedNil); err == nil {
		t.Fatal("typed nil 插件应被拒绝")
	}
	if err := r.Register(&stubPlugin{name: "ok"}); err != nil {
		t.Fatalf("合法插件注册失败: %v", err)
	}
	if got := r.Get(KindDispatch, "ok"); got == nil {
		t.Fatal("合法插件未注册成功")
	}
}
