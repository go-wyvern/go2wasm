// Package weave steers the pilot through moving gaps in the clouds.
package weave

import "github.com/go-wyvern/go2wasm/examples/arcade/host"

type gate struct {
	x, y, drift int32
}

var gates [3]gate
var tick int32

func Start() {
	host.Reset()
	tick = 0
	gates = [3]gate{{405, 225, 1}, {720, 184, -1}, {1035, 300, 1}}
}

func Count() int32    { return int32(len(gates)) }
func X(i int32) int32 { return gates[i].x }
func Y(i int32) int32 { return gates[i].y }
func Radius() int32   { return 90 - min(35, host.Score()*2) }

func Step(target int32) {
	if host.Lives() == 0 {
		return
	}
	host.Fly(target)
	tick++
	for i := range gates {
		g := &gates[i]
		g.x -= 3
		if g.x < -36 {
			g.x += 945
			g.y = host.NextHeight()
		}
		if tick%4 == 0 {
			g.y += g.drift
			if g.y <= 90 || g.y >= 360 {
				g.drift = -g.drift
			}
		}
		// Score once when the gate crosses the pilot's centre.
		if g.x == 150 {
			delta := g.y - host.Height()
			if delta > 14-Radius() && delta < Radius()-14 {
				host.Award()
			} else {
				host.Miss()
			}
		}
	}
}
