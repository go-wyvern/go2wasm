package runtime

// fault is a scratch word in shared memory. A failed Go operation records a
// code and returns before accessing invalid memory. Generated code consumes
// the code before using the result, so recovery can run in a caller module.
const fault = 136

// Optional string header for the concrete type that failed hashing or comparison.
const faultName = 244

const (
	faultNil = iota + 1
	faultBounds
	faultSlice
	faultMakeSlice
	faultNilMap
	faultUnhashable
	faultCompare
	faultAssert
	faultDivide
	faultShift
	faultNilFunc
	faultMakeChan
	faultSendClosed
	faultCloseNil
	faultCloseClosed
	faultMakeSliceCap
	faultUnsafeSliceLen
	faultUnsafeSliceNil
	faultUnsafeStringLen
	faultUnsafeStringNil
	faultBubbleChannel
)
