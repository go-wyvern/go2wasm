//go:build !wasm

package stage

// The native reference runs the callback synchronously with one fixed step.
func (s *Stage) OnStart(f func()) { f() }

func (s *Stage) WaitNextFrame() float64 { return 1.0 / 60 }
