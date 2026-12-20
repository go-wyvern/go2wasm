// Package host owns the pilot and the score that survives guest replacement.
// The viewport is 800 × 450. Each step advances the simulation by 1/60 s.
package host

var height, speed, lives, score, total int32
var seed uint32 = 42

func Reset() {
	height, speed, lives, score = 225, 0, 3, 0
}

func Height() int32 { return height }
func Speed() int32  { return speed }
func Lives() int32  { return lives }
func Score() int32  { return score }
func Total() int32  { return total }

// Fly steers toward an altitude supplied by the keyboard or touchscreen.
// A negative target releases the controls. Each tick limits acceleration.
func Fly(target int32) {
	var desired int32
	if target >= 0 {
		desired = max(-6, min(6, (target-height)/4))
	}
	speed += max(-1, min(1, desired-speed))
	height = max(32, min(418, height+speed))
}

func Award() {
	score++
	total++
}

func Miss() { lives-- }

// NextHeight picks a new target away from the edges of the scene.
func NextHeight() int32 {
	seed = 1664525*seed + 1013904223
	return 92 + int32((seed>>8)%267)
}
