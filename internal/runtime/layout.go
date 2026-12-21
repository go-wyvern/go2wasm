package runtime

const (
	// Only standalone programs that read a profile reserve a sample table.
	profileRate   = 48
	profileBase   = 52
	profileSeed   = 56
	profileSlots  = 1024
	profileStride = 168 // MemProfileRecord and an aligned size-class key
	profileBytes  = profileSlots * profileStride

	heapFreeLimit  = 36  // upper bound on any remaining free block
	weakHead       = 40  // optional weak-pointer registry, not a strong root
	staticRoots    = 44  // end of writable globals, before literal data
	shadowCapacity = 60  // reserved bytes between static data and heap
	heapStatic     = 256 // first byte of global storage
	heapShadow     = 64  // first unused byte of the shadow stack
	heapBase       = 68  // first block, after static storage and the shadow stack
	heapCycles     = 72
	heapLive       = 76 // live block count at the end of the last sweep
	heapFreed      = 80 // cumulative number of reclaimed allocations
	heapEnd        = 84 // first byte past the last block
	heapCount      = 88 // number of physical blocks, including free blocks
	heapFree       = 92 // first free block, or zero
	heapBudget     = 96 // allocation bytes before the next automatic collection

	heapPage     = 65536
	heapMax      = 16384 * heapPage
	heapStack    = 256 * 1024
	heapHeader   = 8
	heapMinBlock = 16
	heapUsed     = 1
	heapMarked   = 2
	heapNoScan   = 4
)

const (
	finalizerHead    = 176
	cleanupHead      = 188
	finalizerBuckets = 256
	heapAllocated    = 144
	heapTotal        = 148
	heapMallocs      = 156
	heapFreedHigh    = 164
	heapForced       = 168
	traceHead        = 172

	// Settings shared with the portable runtime/debug package.
	heapGCPercent = 204
	heapLimit     = 208 // int64
	shadowLimit   = 216
	heapLastGC    = 220 // two words, virtual Unix nanoseconds
	wallClock     = 232

	pending   = 124
	taskExit  = 192 // reserved nil interface returned by recover during Goexit
	carryExit = 200 // a panic temporarily superseded taskExit
)

// Distinguish spawned tasks from one-shot event handlers even on resume.
const spawnedTask = 32
const modeOffset = 28

// Appended task fields preserve the offsets used by existing linked modules.
const taskBubble = 64
const taskFlags = 68
const bubbleTimerTask = 1
const bubbleTimerReady = 4
const channelBubble = 36 // existing padding before channel ring data
