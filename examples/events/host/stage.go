// Package stage keeps a score that outlives its guest scripts.
package stage

type Stage struct {
	Score int32
}

var current Stage

func Current() *Stage { return &current }

func (s *Stage) Add(points int32) { s.Score += points }

func Total() int32 { return current.Score }
