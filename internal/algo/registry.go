package algo

import "sync"

// Registry 启动期静态注册（ALG-002 灰度在 v1.1）。
type Registry struct {
	mu      sync.RWMutex
	plugins map[Kind][]Plugin
}

func NewRegistry() *Registry {
	return &Registry{plugins: map[Kind][]Plugin{}}
}

func (r *Registry) Register(p Plugin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := p.Meta()
	r.plugins[m.Kind] = append(r.plugins[m.Kind], p)
}

// Get 按 kind + name 取插件。name 未命中时返回 nil（fail-fast，契约 7.3）：
// 名称错误或未注册不得静默回退到列表首个插件，由宿主记录降级事件。
func (r *Registry) Get(kind Kind, name string) Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := r.plugins[kind]
	if len(list) == 0 {
		return nil
	}
	if name == "" {
		return list[0]
	}
	for _, p := range list {
		if p.Meta().Name == name {
			return p
		}
	}
	return nil
}

func (r *Registry) List(kind Kind) []Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Plugin(nil), r.plugins[kind]...)
}
