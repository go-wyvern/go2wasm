//go:build ignore

package synctest

import (
	"runtime"
	"time"
)

func Run(f func()) {
	bubble := runtime.RunBubble(f)
	time.ReleaseBubble(bubble)
}

func Wait() { runtime.BubbleWait() }

func IsInBubble() bool { return runtime.CurrentBubble() != 0 }
