package runtime

// Only one task runs at a time. These scratch words are not roots. The
// owner's linked list keeps the active task and suspended frames alive.
const (
	Environment = 100
	ActiveTask  = 104
	Phase       = 108
	Payload     = 112
	Owner       = 120
	Yielding    = 1
	Resuming    = 2
	Named       = 1 << 31
	Recovering  = 128 // one-shot permission for a directly deferred call
	Handlers    = 132 // active functions with a defer stack in this task
	QueueBytes  = 24  // owned tasks, runnable tasks, outstanding channel waits
)

// A function value is either a tagged table handle or the address of an
// environment containing the raw handle followed by aligned captured values.
func functionHandle(f uint32) uint32 {
	if f&Named != 0 {
		return f &^ Named
	}
	return load(nonnull(f))
}
func target(f uint32) uint32 {
	store(Environment, f)
	return slot(functionHandle(f))
}

// Queues consist of a head and a tail. Nodes contain next and previous
// pointers, so selecting a different case or unloading a guest can unlink a
// waiter in constant time without scanning the channel or the ready queue.
func appendNode(queue, node uint32) {
	tail := load(queue + 4)
	if tail == 0 {
		store(queue, node)
	} else {
		store(tail, node)
	}
	store(node+4, tail)
	store(queue+4, node)
}

func unlinkNode(queue, node uint32) {
	prev, next := load(node+4), load(node)
	if prev == 0 {
		store(queue, next)
	} else {
		store(prev, next)
	}
	if next == 0 {
		store(queue+4, prev)
	} else {
		store(next+4, prev)
	}
	zero(node, 8)
}

// A task stays rooted in its owner's list from enqueue until completion.
// Only newly spawned goroutines and runnable continuations also appear
// in the FIFO. Each guest has its own lists, including for work launched
// inside a host method on behalf of the guest.
const (
	Once    = 0
	Repeat  = 1
	Ready   = 2
	waiting = 4  // event.Wait
	parked  = 8  // blocked channel operation
	waking  = 16 // matched channel operation or Gosched

	readyList    = 8
	channelWaits = 16
	rootTicks    = 20

	channelQuantum = 64
	dispatchBudget = 1024

	taskRun         = 8
	taskOwner       = 16
	taskFunc        = 20
	taskEvent       = 24
	taskMode        = modeOffset
	taskFrame       = 32
	taskWait        = 36
	taskComm        = 40
	taskTicks       = 44
	taskSpare       = 48 // continuation records released during the last resume
	taskBuffer      = 52 // reusable channel operation
	taskCacheBytes  = 56
	taskCaller      = 60 // previous task on a synchronous cross-queue entry
	taskBytes       = 72
	frameCacheLimit = 16 << 10
)

func ownerQueue() uint32 {
	if q := load(Owner); q != 0 {
		return q
	}
	return heapStatic
}

func currentBubble() uint32 {
	if task := load(ActiveTask); task != 0 {
		return load(task + taskBubble)
	}
	return 0
}

func enqueue(id, mode uint32) uint32 {
	queue := ownerQueue()
	task := alloc(taskBytes)
	store(task+taskOwner, queue)
	store(task+taskBubble, currentBubble())
	store(task+taskEvent, id)
	appendNode(queue, task)
	if mode == Ready {
		mode |= spawnedTask
		appendNode(queue+readyList, task+taskRun)
	}
	store(task+taskMode, mode)
	return task + taskFunc
}

func wake(task uint32) {
	store(task+taskMode, load(task+taskMode)&^parked|waking)
	appendNode(load(task+taskOwner)+readyList, task+taskRun)
}

// Called only by a synchronous entry or Dispatch. A running task always
// saves its continuation and returns here before another task starts.
// A caller pumping the queue must not catch a different goroutine's panic.
func runTask(task uint32) {
	queue := load(task + taskOwner)
	mode := load(task + taskMode)
	if mode&(Ready|waking) != 0 {
		unlinkNode(queue+readyList, task+taskRun)
	}
	// JavaScript can synchronously dispatch another module while a task
	// is running. Keep the parent rooted in its queue, and restore its
	// scratch state before it can yield or resume a sibling.
	caller, phase, env := load(ActiveTask), load(Phase), load(Environment)
	payloadLo, payloadHi := load(Payload), load(Payload+4)
	store(task+taskCaller, caller)
	store(Phase, 0)
	if mode&(waiting|waking) != 0 {
		store(Phase, Resuming)
	}
	store(task+taskMode, mode&(Repeat|spawnedTask))
	store(task+taskTicks, 0)
	owner, handlers, permission := load(Owner), load(Handlers), load(Recovering)
	store(Owner, queue)
	store(Handlers, 0)
	store(Recovering, 0)
	store(ActiveTask, task)
	trace := load(traceHead)
	store(traceHead, 0)
	invokeEvent(target(load(task + taskFunc)))
	// Goexit unwinds just this invocation. Never expose the exit to
	// the caller which is pumping the queue on behalf of another task.
	if load(pending) == taskExit {
		store(pending, 0)
	}
	store(traceHead, trace)
	store(ActiveTask, caller)
	store(task+taskCaller, 0)
	store(Phase, phase)
	store(Environment, env)
	store(Payload, payloadLo)
	store(Payload+4, payloadHi)
	store(Handlers, handlers)
	store(Recovering, permission)
	store(Owner, owner)
	// Earlier v4 guests restore locals without clearing the saved slots.
	// Reuse frames within the turn, but never retain an unused guest
	// frame (and potentially its object graph) until the next event.
	if queue != heapStatic {
		store(task+taskSpare, 0)
		store(task+taskCacheBytes, 0)
	}
	if load(task+taskMode)&^spawnedTask == Once {
		unlinkNode(queue, task)
	}
}

func runReady(queue uint32) bool {
	node := load(queue + readyList)
	if node == 0 {
		return false
	}
	runTask(node - taskRun)
	return true
}

// Linked modules share one Go scheduler. Queue membership records lifetime
// and roots, not a restriction on which goroutine can complete a channel
// operation. Scan live queues in round-robin order so a synchronous wait can
// make progress through host/guest cycles without favoring a polling caller.
func runReadyShared(first uint32) uint32 {
	for n := uint32(0); n <= MaxGuests; n++ {
		group := (first + n) % (MaxGuests + 1)
		queue := uint32(heapStatic)
		if group != 0 {
			queue = load(RegistryBase + (group-1)*RegistryStride)
		}
		if queue <= HostReservation || load(queue+readyList) == 0 {
			continue
		}
		runReady(queue)
		return group + 1
	}
	return 0
}

// Crossing into another queue is safe. Recursively dispatching or
// detaching any active queue would invalidate an in-progress traversal.
func queueBusy(queue uint32) bool {
	if load(Owner) == queue {
		return true
	}
	for task := load(ActiveTask); task != 0; task = load(task + taskCaller) {
		if load(task+taskOwner) == queue {
			return true
		}
	}
	return false
}

// Deliver an event once per matching registration in the initial snapshot.
// If channel communication is outstanding, allow newly runnable peers to
// finish handoffs in the same dispatch. Bound these extra turns so a pair
// of communicating goroutines cannot monopolize the external event loop.
func runTasks(queue, id uint32) {
	nonnull(queue)
	if queueBusy(queue) {
		trap()
	}
	last := load(queue + 4)
	for task := load(queue); task != 0; {
		next := load(task)
		mode := load(task + taskMode)
		run := mode&(Ready|waking) != 0 || load(task+taskEvent) == id
		if mode&waiting != 0 {
			run = load(task+taskWait) == id
		}
		if run && mode&parked == 0 {
			runTask(task)
		}
		if task == last {
			break
		}
		task = next
	}
	nextReady := uint32(0)
	for turns := uint32(0); turns < dispatchBudget && load(queue+channelWaits) != 0; turns++ {
		nextReady = runReadyShared(nextReady)
		if nextReady == 0 {
			break
		}
	}
}

// From a synchronous call, let the next runnable goroutine have a turn.
// Inside a task, rejoin the tail and resume just after the yield.
func gosched() {
	if load(Phase) == Resuming {
		store(Phase, 0)
		return
	}
	if task := load(ActiveTask); task != 0 {
		wake(task)
		store(Phase, Yielding)
		return
	}
	runReady(ownerQueue())
}

func waitEvent(id uint32) float64 {
	task := nonnull(load(ActiveTask))
	if load(Phase) == Resuming {
		store(Phase, 0)
		return loadFloat(Payload)
	}
	store(task+taskWait, id)
	store(task+taskMode, load(task+taskMode)|waiting)
	store(Phase, Yielding)
	return 0
}

// Unwind inner-to-outer. On resume each caller re-enters only the call
// instruction that yielded. Saved references are ordinary traced heap data.
func pushFrame(size, pc uint32) uint32 {
	task := load(ActiveTask)
	head := task + taskFrame
	// Resume pops outside-in; suspending again saves inside-out. Reuse
	// matching records in that order without allocating on every yield.
	frame := load(task + taskSpare)
	if frame != 0 {
		store(task+taskSpare, load(frame))
		span := load(frame-heapHeader) &^ 7
		store(task+taskCacheBytes, load(task+taskCacheBytes)-span)
		need := size + heapHeader + profileFooter()
		if span < need {
			frame = 0
		} else if span > need && load(task+taskOwner) != heapStatic {
			// A shallower legacy frame may leave old roots in the tail.
			zero(frame+size, span-need)
		}
	}
	if frame == 0 {
		frame = alloc(size)
	}
	store(frame, load(head))
	store(frame+4, pc)
	store(head, frame)
	return frame
}
func popFrame() uint32 {
	task := load(ActiveTask)
	head := task + taskFrame
	frame := nonnull(load(head))
	store(head, load(frame))
	// A transiently deep call must not pin unbounded scratch memory.
	used := load(task+taskCacheBytes) + (load(frame-heapHeader) &^ 7)
	if used <= frameCacheLimit {
		store(task+taskCacheBytes, used)
		store(frame, load(task+taskSpare))
		store(task+taskSpare, frame)
	}
	return frame
}
