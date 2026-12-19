package main

// Pipeline sums the squares of 1 through n for n between 1 and 1000.
func Pipeline(n int32) int32 {
	if n < 1 || n > 1000 {
		return 0
	}
	jobs := make(chan int32)
	results := make(chan int32, 2)
	go func() {
		for x := range jobs {
			results <- x * x
		}
		close(results)
	}()

	// Keep collecting results even when the worker's buffer fills up.
	var sum int32
	for next := int32(1); next <= n; {
		select {
		case jobs <- next:
			next++
		case square := <-results:
			sum += square
		}
	}
	close(jobs)
	for square := range results {
		sum += square
	}
	return sum
}

func main() { Pipeline(4) }
