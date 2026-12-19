package main

import "runtime"

type particle struct {
	position int32
	impulse  *int32
}

// Only the last element's address escapes. Keeping this pointer alive must
// retain its entire 1 KiB allocation even after sample returns.
func sample(value int32) *int32 {
	buf := new([256]int32)
	buf[255] = value
	return &buf[255]
}

func advance(ps []particle, step int32) {
	for i := 0; i < len(ps); i++ {
		p := &ps[i]
		p.position += *p.impulse + int32(i)
		p.impulse = sample(p.position + step)
	}
}

// Simulate replaces eight allocations each round. At collection time the
// surviving samples are reachable through fields in the slice's backing array.
func Simulate(steps int32) int32 {
	ps := make([]particle, 8)
	for i := 0; i < len(ps); i++ {
		ps[i].impulse = sample(int32(i + 1))
	}
	for step := int32(0); step < steps; step++ {
		advance(ps, step)
		runtime.GC()
	}
	var sum int32
	for i := 0; i < len(ps); i++ {
		sum += ps[i].position + *ps[i].impulse
	}
	return sum
}

// At checks a slice index against its length, even when capacity is larger.
func At(index int32) int32 {
	values := make([]int32, 2, 4)
	values[0], values[1] = 7, 11
	return values[index]
}

func main() {
	Simulate(8)
}
