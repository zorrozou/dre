package contracts

const (
	CheckpointVersion      = "+checkpoint/1"
	DefaultCheckpointBytes = 16 << 20
	MaxCheckpointBytes     = 64 << 20
)

func (b Budget) ValidCheckpoint() bool {
	n := b.CheckpointBytes
	return n == 0 || n >= DefaultCheckpointBytes && n <= MaxCheckpointBytes
}

// CheckpointLimit is the serialized budget for one reachable state,
// never a quota for historical pages, memory or exported bytes.
func (b Budget) CheckpointLimit() int {
	if b.ValidCheckpoint() && b.CheckpointBytes != 0 {
		return b.CheckpointBytes
	}
	return DefaultCheckpointBytes
}
