package runtime

const (
	heapStatic = 256 // first byte of global storage
	heapShadow = 64  // first unused byte of the shadow stack
	heapBase   = 68  // first block, after static storage and the shadow stack
	heapCycles = 72
	heapLive   = 76 // live block count at the end of the last sweep
	heapFreed  = 80 // cumulative number of reclaimed allocations
	heapEnd    = 84 // first byte past the last block
	heapCount  = 88 // number of physical blocks, including free blocks
	heapFree   = 92 // first free block, or zero
	heapBudget = 96 // allocation bytes before the next automatic collection

	heapPage     = 65536
	heapMax      = 4096 * heapPage
	heapStack    = 256 * 1024
	heapHeader   = 8
	heapMinBlock = 16
	heapUsed     = 1
	heapMarked   = 2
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
