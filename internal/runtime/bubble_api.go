//go:build ignore

package runtime

import "unsafe"

type testBubble struct {
	clock    int64
	waiter   uint32
	finished bool
}

func CurrentBubble() uintptr {
	// Older ABI-v4 hosts have neither these appended task fields nor a
	// bubble-aware scheduler. Ordinary callers keep working on such hosts.
	if word(weakHead)&2 == 0 {
		return 0
	}
	if task := word(104); task != 0 {
		return uintptr(word(uintptr(task + taskBubble)))
	}
	return 0
}

func BubbleClock() unsafe.Pointer {
	if bubble := CurrentBubble(); bubble != 0 {
		return unsafe.Pointer(bubble)
	}
	return nil
}

func bubbleDurable(task uint32, bubble uintptr) bool {
	// Channel waits are durable only when every non-nil case belongs to
	// this bubble. An event wait or a runnable goroutine is not durable.
	if word(uintptr(task+modeOffset))&8 == 0 {
		return false
	}
	if word(uintptr(task+taskFlags))&2 != 0 {
		return true
	}
	op := uintptr(word(uintptr(task + 40)))
	for i, n := uint32(0), word(op); i < n; i++ {
		channel := word(op + 16 + uintptr(i)*32 + 12)
		if channel != 0 && uintptr(word(uintptr(channel+channelBubble))) != bubble {
			return false
		}
	}
	return true
}

func bubbleState(bubble uintptr, ignoreWaiter bool) (users, timers uint32, durable bool) {
	durable = true
	current := word(104)
	waiter := (*testBubble)(unsafe.Pointer(bubble)).waiter
	// ABI-v4 reserves 64 queue groups. Membership controls object lifetime;
	// goroutines in one bubble may run in any live host or guest queue.
	for group := uint32(0); group < 64; group++ {
		queue := uint32(heapStatic)
		if group != 0 {
			queue = word(uintptr(heapStatic + 24 + (group-1)*8))
		}
		if queue <= 1 {
			continue
		}
		for task := word(uintptr(queue)); task != 0; task = word(uintptr(task)) {
			if task == current || uintptr(word(uintptr(task+taskBubble))) != bubble {
				continue
			}
			flags := word(uintptr(task + taskFlags))
			if flags&bubbleTimerTask != 0 && flags&bubbleTimerReady == 0 {
				timers++
				continue
			}
			if ignoreWaiter && task == waiter {
				continue
			}
			users++
			if !bubbleDurable(task, bubble) {
				durable = false
			}
		}
	}
	return
}

func BubbleWait() {
	id := CurrentBubble()
	if id == 0 {
		panic("synctest: Wait called from outside a bubble")
	}
	bubble := (*testBubble)(unsafe.Pointer(id))
	if bubble.waiter != 0 {
		panic("synctest: Wait called concurrently")
	}
	bubble.waiter = word(104)
	defer func() { bubble.waiter = 0 }()
	for {
		_, _, durable := bubbleState(id, false)
		if durable {
			return
		}
		Gosched()
	}
}

func BubbleTimerTask() {
	if CurrentBubble() == 0 {
		panic("synctest: timer task outside bubble")
	}
	task := uintptr(word(104))
	*(*uint32)(unsafe.Pointer(task + taskFlags)) |= bubbleTimerTask
}

func BubbleTimerReady(ready bool) {
	if CurrentBubble() == 0 {
		return
	}
	flags := (*uint32)(unsafe.Pointer(uintptr(word(104) + taskFlags)))
	if ready {
		*flags |= bubbleTimerReady
	} else {
		*flags &^= bubbleTimerReady
	}
}

func BubbleCanAdvance() bool {
	id := CurrentBubble()
	if id == 0 {
		return true
	}
	bubble := (*testBubble)(unsafe.Pointer(id))
	if bubble.finished || bubble.waiter != 0 {
		return false
	}
	_, _, durable := bubbleState(id, false)
	return durable
}

func BubbleFinished() bool {
	id := CurrentBubble()
	return id != 0 && (*testBubble)(unsafe.Pointer(id)).finished
}

func RunBubble(f func()) uintptr {
	if CurrentBubble() != 0 {
		panic("synctest: nested bubble")
	}
	if word(weakHead)&2 == 0 {
		panic("synctest: host runtime does not support bubbles")
	}
	bubble := &testBubble{clock: 946684800000000000}
	done := make(chan struct{})
	go func() {
		*(*uint32)(unsafe.Pointer(uintptr(word(104) + taskBubble))) = uint32(uintptr(unsafe.Pointer(bubble)))
		defer func() {
			bubble.finished = true
			for {
				users, timers, durable := bubbleState(uintptr(unsafe.Pointer(bubble)), false)
				if users == 0 && timers == 0 {
					break
				}
				if users != 0 && durable {
					panic("synctest: deadlock: bubble root has exited")
				}
				Gosched()
			}
			close(done)
		}()
		f()
	}()
	<-done
	return uintptr(unsafe.Pointer(bubble))
}

// Sync mutexes are not durably blocking, and may be unlocked outside a
// bubble. Their private channels therefore have no bubble association.
func UnbubbleChannel(cell unsafe.Pointer) {
	if CurrentBubble() == 0 {
		return
	}
	channel := word(uintptr(cell))
	if channel != 0 {
		*(*uint32)(unsafe.Pointer(uintptr(channel + channelBubble))) = 0
	}
}

func LeaveBubble() uintptr {
	bubble := CurrentBubble()
	if bubble != 0 {
		*(*uint32)(unsafe.Pointer(uintptr(word(104) + taskBubble))) = 0
	}
	return bubble
}

func RestoreBubble(bubble uintptr) {
	if bubble != 0 {
		*(*uint32)(unsafe.Pointer(uintptr(word(104) + taskBubble))) = uint32(bubble)
	}
}

func IsHeapPointer(ptr unsafe.Pointer) bool {
	p := uintptr(ptr)
	return p >= uintptr(word(heapBase)+heapHeader) && p < uintptr(word(heapEnd))
}

func BeginDurableWait() {
	if CurrentBubble() != 0 {
		*(*uint32)(unsafe.Pointer(uintptr(word(104) + taskFlags))) |= 2
	}
}

func EndDurableWait() {
	if CurrentBubble() != 0 {
		*(*uint32)(unsafe.Pointer(uintptr(word(104) + taskFlags))) &^= 2
	}
}
