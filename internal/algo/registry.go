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
