package state

// BackgroundLifecycleRevision invalidates process-local catalogue snapshots.
// This does not track out-of-process writes to the state database.
func (d *DB) BackgroundLifecycleRevision() uint64 { return d.backgroundLifecycleRevision.Load() }

// InvalidateBackgroundLifecycles is called by the catalogue after a commit
// that can change the native-keyed override set.
func (d *DB) InvalidateBackgroundLifecycles() { d.backgroundLifecycleRevision.Add(1) }
