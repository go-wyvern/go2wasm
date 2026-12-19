package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
)

// Score prints the sorted measurements and returns the rounded mean.
func Score(n int32) int32 {
	samples := []int{int(n), 9, 2, 5}
	slices.Sort(samples)
	total := 0
	for _, v := range samples {
		total += v
	}
	mean := float64(total) / float64(len(samples))
	fmt.Printf("samples %v\nmean %s\n", samples, strconv.FormatFloat(mean, 'f', 2, 64))
	return int32(math.Round(mean))
}
func main() { Score(7) }
