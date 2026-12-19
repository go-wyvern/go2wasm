package stage

import "github.com/go-wyvern/go2wasm/event"

// This host defines event 0 as startup and event 1 as a frame with elapsed seconds.
func (s *Stage) OnStart(f func()) { event.Once(0, f) }

func (s *Stage) WaitNextFrame() float64 { return event.Wait(1) }
