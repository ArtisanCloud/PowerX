package agent

import routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"

// SetBusinessRouting is invoked by Core bootstrap with server-owned adapters.
// All engines and the durable task invoker use the same registration.
func (m *Manager) SetBusinessRouting(router *routing.Router, selector routing.Selector) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.businessRouter, m.businessSelector = router, selector
}

func (m *Manager) BusinessRouting() (*routing.Router, routing.Selector) {
	if m == nil {
		return nil, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.businessRouter, m.businessSelector
}
