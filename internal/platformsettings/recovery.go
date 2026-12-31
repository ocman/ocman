package platformsettings

// RequestRecoveryReload shares the authoritative idle checks without fencing
// new work or changing saved platform selection. Settings writes cannot cancel
// a recovery reload that has already been requested.
func (m *Module) RequestRecoveryReload() bool {
	return m.requestRecoveryReload("")
}

func (m *Module) RequestConnectionReload(id string) bool {
	return m.requestRecoveryReload(id)
}

func (m *Module) requestRecoveryReload(connectionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reload == nil {
		return false
	}
	m.recoveryPending = true
	if connectionID != "" {
		if m.connectionReloads == nil {
			m.connectionReloads = make(map[string]struct{})
		}
		m.connectionReloads[connectionID] = struct{}{}
	}
	return true
}

func (m *Module) ConnectionReloadPending(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, pending := m.connectionReloads[id]
	return pending
}

// DrainQueueBeforeReload keeps the legacy selection change and recovery checks
// intact. Activating a saved connection can carry durable queues across reload.
func (m *Module) DrainQueueBeforeReload() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pending || len(m.connectionReloads) == 0
}
