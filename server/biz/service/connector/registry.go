package connector

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// AdapterRegistry maps connector kinds to pluggable AdapterFactory instances.
type AdapterRegistry struct {
	mu        sync.RWMutex
	factories map[string]AdapterFactory
}

// NewAdapterRegistry constructs an empty AdapterRegistry.
func NewAdapterRegistry() *AdapterRegistry {
	return &AdapterRegistry{factories: make(map[string]AdapterFactory)}
}

// Register binds factory to its normalized kind. When replace is false,
// registering an already-present kind returns an error.
func (r *AdapterRegistry) Register(factory AdapterFactory, replace bool) error {
	if factory == nil {
		return errno.ConnectorInvalidConfig.WithMessage("Adapter factory must not be nil.")
	}
	kind := strings.ToLower(strings.TrimSpace(factory.Kind()))
	if kind == "" {
		return errno.ConnectorInvalidConfig.WithMessage("Adapter factory kind must not be empty.")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[kind]; exists && !replace {
		return errno.Conflict.WithMessage(fmt.Sprintf("Connector adapter kind %q is already registered.", kind))
	}
	r.factories[kind] = factory
	return nil
}

// Unregister removes the factory for kind and reports whether it existed.
func (r *AdapterRegistry) Unregister(kind string) bool {
	norm := strings.ToLower(strings.TrimSpace(kind))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[norm]; !exists {
		return false
	}
	delete(r.factories, norm)
	return true
}

// Has reports whether an adapter factory is registered for kind.
func (r *AdapterRegistry) Has(kind string) bool {
	norm := strings.ToLower(strings.TrimSpace(kind))
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.factories[norm]
	return ok
}

// Kinds returns a sorted snapshot of registered adapter kinds.
func (r *AdapterRegistry) Kinds() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.factories))
	for k := range r.factories {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Get returns the factory registered for kind or errno.ConnectorAdapterNotRegistered.
func (r *AdapterRegistry) Get(kind string) (AdapterFactory, error) {
	norm := strings.ToLower(strings.TrimSpace(kind))
	r.mu.RLock()
	factory, ok := r.factories[norm]
	r.mu.RUnlock()
	if !ok {
		return nil, errno.ConnectorAdapterNotRegistered.
			WithMessage(fmt.Sprintf("Connector adapter %q is not registered.", kind)).
			WithDetails(map[string]string{"kind": kind})
	}
	return factory, nil
}

// Create builds a new Adapter instance for cfg.Kind.
func (r *AdapterRegistry) Create(cfg RuntimeConfig, secrets SecretStore) (Adapter, error) {
	factory, err := r.Get(cfg.Kind)
	if err != nil {
		return nil, err
	}
	return factory.Create(cfg, secrets)
}
