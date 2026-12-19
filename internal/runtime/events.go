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
	QueueBytes  = 8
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

// Each queue is rooted by its guest's globals or by the host at group
// zero. A registration made inside host code belongs to the calling guest.
// Task layout: next, callback, event, continuation, wait ID and mode.
const (
	Once    = 0
	Repeat  = 1
	Ready   = 2 // a go statement runs on the next scheduler turn
	waiting = 4
)

// Return the slot in which the caller will store its function value.
// Link first so allocating a captured environment cannot lose the task.
func enqueue(id, mode uint32) uint32 {
	queue := load(Owner)
	if queue == 0 {
		queue = heapStatic
	}
	task := alloc(24)
	store(task+8, id)
	store(task+20, mode)
	tail := load(queue + 4)
	if tail == 0 {
		store(queue, task)
	} else {
		store(tail, task)
	}
	store(queue+4, task)
	return task + 4
}

// Run a snapshot of the queue. A task either starts, resumes, or stays
// parked. New registrations are first eligible on the next scheduler turn.
func runTasks(queue, id uint32) {
	nonnull(queue)
	if load(ActiveTask) != 0 || load(Owner) != 0 {
		trap()
	}
	store(Owner, queue)
	last := load(queue + 4)
	prev := queue
	for task := load(queue); task != 0; {
		mode := load(task + 20)
		run := mode == Ready || load(task+8) == id
		if mode&waiting != 0 {
			run = load(task+16) == id
		}
		if run {
			store(ActiveTask, task)
			if mode&waiting != 0 {
				store(Phase, Resuming)
				store(task+20, mode&^waiting)
			}
			invokeEvent(target(load(task + 4)))
			store(ActiveTask, 0)
			store(Phase, 0)
			if load(task+20)&(waiting|Repeat) == 0 {
				store(prev, load(task))
				if task == load(queue+4) {
					if prev == queue {
						prev = 0
					}
					store(queue+4, prev)
				}
			} else {
				prev = task
			}
		} else {
			prev = task
		}
		if task == last {
			break
		}
		task = load(task)
	}
	store(Owner, 0)
}

func waitEvent(id uint32) float64 {
	task := nonnull(load(ActiveTask))
	if load(Phase) == Resuming {
		store(Phase, 0)
		return loadFloat(Payload)
	}
	store(task+16, id)
	store(task+20, load(task+20)|waiting)
	store(Phase, Yielding)
	return 0
}

// Unwind inner-to-outer. On resume each caller re-enters only the call
// instruction that yielded. Saved references are ordinary traced heap data.
func pushFrame(size, pc uint32) uint32 {
	head := load(ActiveTask) + 12
	frame := alloc(size)
	store(frame, load(head))
	store(frame+4, pc)
	store(head, frame)
	return frame
}
func popFrame() uint32 {
	head := load(ActiveTask) + 12
	frame := nonnull(load(head))
	store(head, load(frame))
	return frame
}
