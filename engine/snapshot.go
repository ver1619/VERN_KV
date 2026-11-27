// Point-in-time read Snapshot tracking active sequence watermarks so compaction preserves live snapshot versions.
package engine

// Snapshot represents a stable read view.
// A snapshot guarantees that reads will only observe versions with sequence numbers <= ReadSeq.
type Snapshot struct {
	ReadSeq uint64

	db   *DB
	prev *Snapshot
	next *Snapshot
}

// ReadOptions controls read behavior.
// If Snapshot is nil, reads observe the latest state.
type ReadOptions struct {
	Snapshot *Snapshot
}
