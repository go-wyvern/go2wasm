// Package event exposes the cooperative scheduler provided by go2wasm.
//
// Applications define their own event IDs and deliver payloads through
// Host.Dispatch or Guest.Dispatch. An event reaches only handlers already
// registered when dispatch began. Goroutines may run during the same
// dispatch to complete channel operations. Tasks cooperate on one thread.
//
// These signatures are available to Go tools. The go2wasm compiler
// replaces calls with Wasm runtime operations. A program built with the
// standard Go compiler has no go2wasm instance and calls will panic.
package event

const unavailable = "event requires a go2wasm-compiled module"

// On registers f for each occurrence of id. A suspended f will not be
// entered again until the original invocation has completed.
func On(id uint32, f func()) { panic(unavailable) }

// Once registers f for the next occurrence of id and removes it when
// it returns, even if it waits for further events along the way.
func Once(id uint32, f func()) { panic(unavailable) }

// Wait parks the current task until a later dispatch of id, then returns
// the supplied value. Calling Wait outside a dispatched task traps.
func Wait(id uint32) float64 { panic(unavailable) }
