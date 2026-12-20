// Package gather challenges the pilot to collect every star.
package gather

import "github.com/go-wyvern/go2wasm/examples/arcade/host"

type star struct {
	x, y      int32
	collected bool
}

var stars [5]star

func Start() {
	host.Reset()
	for i, y := range [...]int32{225, 140, 276, 210, 112} {
		stars[i] = star{x: 360 + int32(i)*200, y: y}
	}
}

func Count() int32 { return int32(len(stars)) }
func X(i int32) int32 {
	if stars[i].collected {
		return -100
	}
	return stars[i].x
}
func Y(i int32) int32 { return stars[i].y }

func Step(target int32) {
	if host.Lives() == 0 {
		return
	}
	host.Fly(target)
	speed := 3 + min(2, host.Score()/12)
	for i := range stars {
		s := &stars[i]
		s.x -= speed
		if s.x < -24 {
			*s = star{x: s.x + 1000, y: host.NextHeight()}
		}
		dx, dy := s.x-150, s.y-host.Height()
		if !s.collected && dx*dx+dy*dy <= 36*36 {
			s.collected = true
			host.Award()
		}
		if !s.collected && dx < -36 && dx+speed >= -36 {
			host.Miss()
		}
	}
}
