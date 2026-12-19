package llmservice

import (
	"context"
	"sync/atomic"
)

// serviceRegistryReadOnlyLoader carries the runtime cache loader that the
// HTTP layer installs. The cache lives in the HTTP package because it also
// serves the provider and prompt-config caches; packages that cannot import
// it (IM system-free resolution, invitation code generation) reach the same
// snapshot through LoadCachedServiceRegistryReadOnly (P3-1).
type serviceRegistryReadOnlyLoader struct {
	fn func(context.Context, SystemSettingsRepository) (*Registry, error)
}

var serviceRegistryReadOnlyLoaderHolder atomic.Value

// SetServiceRegistryReadOnlyLoader installs the read-only registry loader used
// by LoadCachedServiceRegistryReadOnly. Passing nil restores the direct load
// fallback. The loader must return a normalized registry that callers only
// read: no Normalize, no slice writes.
func SetServiceRegistryReadOnlyLoader(fn func(context.Context, SystemSettingsRepository) (*Registry, error)) {
	serviceRegistryReadOnlyLoaderHolder.Store(serviceRegistryReadOnlyLoader{fn: fn})
}

// LoadCachedServiceRegistryReadOnly returns the normalized read-only service
// registry of one tenant. When the HTTP runtime cache is linked it serves the
// immutable cached snapshot; otherwise (unit tests of a single package) it
// falls back to a fresh LoadServiceRegistry. Callers must not mutate the
// returned registry.
func LoadCachedServiceRegistryReadOnly(ctx context.Context, system SystemSettingsRepository) (*Registry, error) {
	if holder, ok := serviceRegistryReadOnlyLoaderHolder.Load().(serviceRegistryReadOnlyLoader); ok && holder.fn != nil {
		return holder.fn(ctx, system)
	}
	return LoadServiceRegistry(ctx, system)
}
