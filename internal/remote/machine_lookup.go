package remote

// InventoryLoaded reports whether a connected remote's project inventory was
// read. Without it, RemoteProjects omits that remote rather than list nothing.
func (m *Manager) InventoryLoaded(remoteID string) bool {
	m.invMu.RLock()
	defer m.invMu.RUnlock()
	_, ok := m.inventory[remoteID]
	return ok
}

// Selectable reports whether the owner accepts new sessions on this
// connection: an account can be connected but disabled or not ready there.
// Unnamed platforms have no such state, and older owners never report it.
func (p *remotePlatform) Selectable() bool {
	for _, entry := range p.conn.ConnectionPlatforms() {
		if entry.ID == p.base {
			return entry.Selectable || entry.ID == entry.Kind
		}
	}
	return false
}
