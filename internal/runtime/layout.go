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
)
