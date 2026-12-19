package main

const badSeconds = "timeout must be between 1 and 60 seconds"

func checked(seconds int32) int32 {
	if seconds < 1 || seconds > 60 {
		panic(badSeconds)
	}
	return seconds
}

// Timeout uses five seconds for invalid input and returns milliseconds.
func Timeout(seconds int32) (ms int32) {
	// This runs last, including after recovery.
	defer func() { ms *= 1000 }()
	defer func() {
		if cause := recover(); cause != nil {
			if cause != badSeconds {
				panic(cause)
			}
			ms = 5
		}
	}()
	return checked(seconds)
}

func main() { Timeout(0) }
