package main

func square(x int32) int32 { return x * x }

// SumSquares exercises a loop, two Phi values and a private helper call.
func SumSquares(n int32) int32 {
	var total int32
	for i := int32(1); i <= n; i++ {
		total += square(i)
	}
	return total
}

// Fib exercises recursion and conditional branches.
func Fib(n int32) int32 {
	if n < 2 {
		return n
	}
	return Fib(n-1) + Fib(n-2)
}

func main() {
	SumSquares(10)
}
