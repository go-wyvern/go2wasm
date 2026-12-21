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

// TypeDirectory points to immutable host metadata outside the GC roots.
// No guest addresses may be published here, including on a guest reload.
const TypeDirectory = 40

// bindTypes resolves references to the host's canonical reflect.Type nodes.
// Compare both halves of the descriptor ID, including the generation XOR
// used to distinguish types defined by independent guest instances.
func bindTypes(pool, offsets, count uint32) {
	table := load(TypeDirectory)
	if table == 0 {
		return
	}
	mask := load(table)
	for i := uint32(0); i < count; i++ {
		edge := pool + load(offsets+i*4)
		node := load(edge)
		desc := load(node)
		low, high := load(desc), load(desc+4)
		for index := low & mask; ; index = (index + 1) & mask {
			host := load(table + 4 + index*4)
			if host == 0 {
				break
			}
			candidate := load(host)
			if load(candidate) != low || load(candidate+4) != high {
				continue
			}
			// A type reachable only as layout metadata in the host might
			// lack call adapters needed by code running in the guest.
			if load(candidate+12) >= load(desc+12) &&
				(load(node+104) == 0 || load(host+104) != 0) &&
				(load(node+108) == 0 || load(host+108) != 0) &&
				(load(node+112) == 0 || load(host+112) != 0) {
				store(edge, host)
			}
			break
		}
	}
}
