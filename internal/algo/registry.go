package algo

import (
	"fmt"
	"reflect"
	"sync"
)

// Registry 启动期静态注册（ALG-002 灰度在 v1.1）。
type Registry struct {
	mu      sync.RWMutex
	plugins map[Kind][]Plugin
}

func NewRegistry() *Registry {
	return &Registry{plugins: map[Kind][]Plugin{}}
}

// Register 注册插件并校验非零值（algorithm-contracts 7.3 / G-34）。
func (r *Registry) Register(p Plugin) error {
	if p == nil {
		return fmt.Errorf("插件注册失败：不能为 nil")
	}
	if v := reflect.ValueOf(p); (v.Kind() == reflect.Ptr || v.Kind() == reflect.Map || v.Kind() == reflect.Slice ||
		v.Kind() == reflect.Interface || v.Kind() == reflect.Func || v.Kind() == reflect.Chan) && v.IsNil() {
		return fmt.Errorf("插件注册失败：不能为零值实例")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m := p.Meta()
	r.plugins[m.Kind] = append(r.plugins[m.Kind], p)
	return nil
}

func (r *Registry) Get(kind Kind, name string) Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := r.plugins[kind]
	if len(list) == 0 {
		return nil
	}
	if name != "" {
		for _, p := range list {
			if p.Meta().Name == name {
				return p
			}
		}
	}
	return list[0]
}

func (r *Registry) List(kind Kind) []Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Plugin(nil), r.plugins[kind]...)
}
