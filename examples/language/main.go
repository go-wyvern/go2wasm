package main

func counts[T comparable](items []T) map[T]int {
	m := make(map[T]int)
	for _, item := range items {
		m[item]++
	}
	return m
}

// Walk returns the squared distance from the origin after repeating a path.
func Walk(repeats int32) int32 {
	steps := counts([]rune("→↑→↓→↑"))
	x := steps['→'] - steps['←']
	y := steps['↑'] - steps['↓']
	z := complex(float64(x), float64(y)) * complex(float64(repeats), 0)
	return int32(real(z)*real(z) + imag(z)*imag(z))
}

func main() { Walk(2) }
