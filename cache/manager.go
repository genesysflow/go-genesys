package cache

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Config configures the cache manager.
type Config struct {
	// Default is the name of the default store.
	Default string `yaml:"default" json:"default"`

	// Stores defines the available cache stores.
	Stores map[string]StoreConfig `yaml:"stores" json:"stores"`
}

// StoreConfig configures a single cache store.
type StoreConfig struct {
	// Driver is the store driver: memory, file, or redis.
	Driver string `yaml:"driver" json:"driver"`

	// Path is the storage directory for the file driver.
	Path string `yaml:"path" json:"path"`

	// Addr is the Redis host:port for the redis driver.
	Addr string `yaml:"addr" json:"addr"`

	// Password is the Redis AUTH password.
	Password string `yaml:"password" json:"password"`

	// DB is the Redis database number.
	DB int `yaml:"db" json:"db"`

	// Prefix namespaces the redis driver's keys (default "cache:").
	Prefix string `yaml:"prefix" json:"prefix"`
}

// Manager manages cache stores.
type Manager struct {
	stores       map[string]Store
	configs      map[string]StoreConfig
	defaultStore string
	mu           sync.RWMutex
}

// NewManager creates a cache manager with a memory default store.
func NewManager() *Manager {
	return &Manager{
		stores:       make(map[string]Store),
		configs:      make(map[string]StoreConfig),
		defaultStore: "memory",
	}
}

// NewManagerWithConfig creates a cache manager whose stores are built
// lazily from configuration.
func NewManagerWithConfig(cfg Config) *Manager {
	m := NewManager()
	m.Configure(cfg)
	return m
}

// Configure applies store configuration to the manager. Existing stores are
// kept; configured stores are built lazily on first use.
func (m *Manager) Configure(cfg Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg.Default != "" {
		m.defaultStore = cfg.Default
	}
	for name, storeCfg := range cfg.Stores {
		m.configs[name] = storeCfg
	}
}

// Store returns a cache store by name (default store when omitted).
func (m *Manager) Store(name ...string) (Store, error) {
	storeName := m.defaultStore
	if len(name) > 0 && name[0] != "" {
		storeName = name[0]
	}

	m.mu.RLock()
	store, ok := m.stores[storeName]
	m.mu.RUnlock()
	if ok {
		return store, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if store, ok := m.stores[storeName]; ok {
		return store, nil
	}

	store, err := m.build(storeName)
	if err != nil {
		return nil, err
	}
	m.stores[storeName] = store
	return store, nil
}

// build creates a store from configuration; the memory store works with no config.
func (m *Manager) build(name string) (Store, error) {
	cfg, hasConfig := m.configs[name]
	if !hasConfig {
		if name == "memory" {
			return NewMemoryStore(), nil
		}
		return nil, fmt.Errorf("cache store [%s] not found", name)
	}

	switch cfg.Driver {
	case "memory", "":
		return NewMemoryStore(), nil
	case "file":
		path := cfg.Path
		if path == "" {
			path = "storage/cache"
		}
		return NewFileStore(path)
	case "redis":
		return NewRedisStore(RedisConfig{
			Addr:     cfg.Addr,
			Password: cfg.Password,
			DB:       cfg.DB,
			Prefix:   cfg.Prefix,
		}), nil
	default:
		return nil, fmt.Errorf("cache driver [%s] is not supported", cfg.Driver)
	}
}

// SetDefaultStore changes the default store name.
func (m *Manager) SetDefaultStore(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.defaultStore = name
}

// DefaultStore returns the default store name.
func (m *Manager) DefaultStore() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.defaultStore
}

// Register registers a pre-built cache store (e.g. a custom driver).
func (m *Manager) Register(name string, store Store) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stores[name] = store
}

// cacheDrivers are the drivers a configured store may name.
var cacheDrivers = []string{"memory", "file", "redis"}

// CheckConfig reports what the configuration names that does not exist:
// a store whose driver is not one of memory, file and redis, and a
// default store that is neither configured nor registered. A store
// registered by name with Register needs no driver, so its configuration
// is not checked. Every problem is reported, not only the first.
//
// Nothing is built or connected: a store whose driver is right but whose
// redis is down still fails on first use.
func (m *Manager) CheckConfig() error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.configs))
	for name := range m.configs {
		names = append(names, name)
	}
	sort.Strings(names)

	var problems []error
	for _, name := range names {
		if _, registered := m.stores[name]; registered {
			continue
		}
		driver := m.configs[name].Driver
		if driver == "" || slices.Contains(cacheDrivers, driver) {
			continue
		}
		problems = append(problems, fmt.Errorf("cache: cache store %q has unknown driver %q (one of %s)",
			name, driver, strings.Join(cacheDrivers, ", ")))
	}

	_, configured := m.configs[m.defaultStore]
	_, registered := m.stores[m.defaultStore]
	if !configured && !registered && m.defaultStore != "memory" {
		problems = append(problems, fmt.Errorf(
			"cache: cache.default names store %q, which is not configured (stores: %s; memory needs no configuration)",
			m.defaultStore, strings.Join(names, ", ")))
	}
	return errors.Join(problems...)
}
