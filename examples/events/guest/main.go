package main

import (
	"example.org/script/rules"
	"example.org/stage"
)

type scorer interface {
	Add(int32)
}

func award(s scorer, points int32) { s.Add(points) }

// Setup registers one callback and returns the expected final score for
// a fresh stage. Value reports the actual score between scheduler steps.
func Setup(points int32) int32 {
	s := stage.Current()
	bonus := rules.Bonus(points)
	s.OnStart(func() {
		award(s, points)
		dt := s.WaitNextFrame()
		if dt > 0 {
			award(s, bonus)
		}
	})
	return points + bonus
}

func Value() int32 { return stage.Total() }

func main() { Setup(5) }
