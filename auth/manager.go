package auth

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Manager holds the application's named guards.
type Manager struct {
	guards       map[string]Guard
	defaultGuard string
	mu           sync.RWMutex
}

// NewManager creates an auth manager. The first registered guard becomes
// the default unless SetDefaultGuard is called.
func NewManager() *Manager {
	return &Manager{guards: make(map[string]Guard)}
}

// RegisterGuard registers a named guard.
func (m *Manager) RegisterGuard(name string, guard Guard) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.guards[name] = guard
	if m.defaultGuard == "" {
		m.defaultGuard = name
	}
}

// SetDefaultGuard sets the default guard name.
func (m *Manager) SetDefaultGuard(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.defaultGuard = name
}

// Guard returns a guard by name (default guard when omitted).
func (m *Manager) Guard(name ...string) (Guard, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	guardName := m.defaultGuard
	if len(name) > 0 && name[0] != "" {
		guardName = name[0]
	}
	guard, ok := m.guards[guardName]
	if !ok {
		return nil, m.unknownGuard(guardName)
	}
	return guard, nil
}

// unknownGuard says that name is not a guard, and which ones are. The
// caller holds the lock.
func (m *Manager) unknownGuard(name string) error {
	if len(m.guards) == 0 {
		return fmt.Errorf("auth: guard [%s] is not registered, and no guard is - configure the application with WithAuth", name)
	}
	names := make([]string, 0, len(m.guards))
	for registered := range m.guards {
		names = append(names, registered)
	}
	sort.Strings(names)
	return fmt.Errorf("auth: guard [%s] is not registered (registered: %s)", name, strings.Join(names, ", "))
}

// CheckDefault reports a default guard that is not registered. A manager
// with no guards at all has nothing to default to and is not reported.
func (m *Manager) CheckDefault() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.guards) == 0 {
		return nil
	}
	if _, ok := m.guards[m.defaultGuard]; !ok {
		return m.unknownGuard(m.defaultGuard)
	}
	return nil
}

// MustGuard returns a guard by name or panics.
func (m *Manager) MustGuard(name ...string) Guard {
	guard, err := m.Guard(name...)
	if err != nil {
		panic(err)
	}
	return guard
}
