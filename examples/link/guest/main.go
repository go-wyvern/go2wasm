package main

import "host"

var calls int32

func advance(c *host.Counter, delta int32) int32 {
	c.Total += delta
	calls++
	return 2*c.Total + calls
}

// Step updates the host total and counts calls in this guest only.
func Step(delta int32) int32 { return host.Apply(advance, delta) }

func main() { Step(5) }
