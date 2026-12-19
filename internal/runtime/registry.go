package runtime

// The low 14 bits of a function value address the shared table. Group zero
// belongs to the host. A guest owns one group for the lifetime of an instance.
// The high bits identify the generation, preventing stale callbacks from
// calling a replacement guest. Slot zero is never used for a function.
const (
	GroupSize     = 256
	TableSize     = 64 * GroupSize
	MaxGuests     = TableSize/GroupSize - 1
	RegistryBytes = QueueBytes + MaxGuests*8
)

// Each registry entry occupies two words in the host's static GC roots:
// a pointer to the guest globals and a generation. Guest globals are one
// heap allocation so an escaped interior pointer survives detachment.
func attach(size uint32) (uint32, uint32) {
	for group := uint32(1); group <= MaxGuests; group++ {
		entry := heapStatic + QueueBytes + (group-1)*8
		if load(entry) == 0 {
			generation := (load(entry+4) + 1) * TableSize
			if generation >= Named { // Retire this group on wrap.
				continue
			}
			base := alloc(size)
			store(entry, base)
			// Store the small ordinal so a conservative scan cannot
			// mistake the generation word for a heap address.
			store(entry+4, generation/TableSize)
			return base, generation + group*GroupSize
		}
	}
	trap()
	return 0, 0
}

func slot(handle uint32) uint32 {
	id := handle & (TableSize - 1)
	if id == 0 {
		trap()
	}
	group := id / GroupSize
	if group != 0 {
		entry := heapStatic + QueueBytes + (group-1)*8
		if load(entry) == 0 || load(entry+4)*TableSize != handle-id {
			trap()
		}
	}
	return id
}

func detach(handle uint32) {
	group := slot(handle) / GroupSize
	if group == 0 {
		trap()
	}
	entry := heapStatic + QueueBytes + (group-1)*8
	queue := load(entry)
	// A channel can outlive this guest. Remove its suspended operations
	// before dropping the queue so no other module can wake a stale task.
	for task := load(queue); task != 0; task = load(task) {
		if load(task+taskMode)&parked != 0 {
			cancelWait(load(task + taskComm))
		}
	}
	zero(queue, QueueBytes)
	store(entry, 0)
}
