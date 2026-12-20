package runtime

// The low bits of a function value address the shared table. The host owns
// group zero and may reserve contiguous groups after it. A guest owns one
// group for the lifetime of an instance.
// The high bits identify the generation, preventing stale callbacks from
// calling a replacement guest. Slot zero is never used for a function.
const (
	HostReservation = 1 // non-pointer with generation zero, never a guest queue
	TableSize       = 64 * GroupSize
	MaxGuests       = TableSize/GroupSize - 1
	RegistryBase    = heapStatic + QueueBytes
	RegistryStride  = 8
	RegistryBytes   = QueueBytes + MaxGuests*RegistryStride
)

// Each registry entry occupies two words in the host's static GC roots:
// a pointer to the guest globals and a generation. Guest globals are one
// heap allocation so an escaped interior pointer survives detachment.
func attach(size uint32) (uint32, uint32) {
	for group := uint32(1); group <= MaxGuests; group++ {
		entry := RegistryBase + (group-1)*RegistryStride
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
		entry := RegistryBase + (group-1)*RegistryStride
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
	entry := RegistryBase + (group-1)*RegistryStride
	queue := load(entry)
	if queue == HostReservation || queueBusy(queue) {
		trap()
	}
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
