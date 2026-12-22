package runtime

// A channel is a header followed by a ring of eight-byte SSA slots. A slot
// holds a scalar or a reference to an immutable snapshot, just as in a
// closure. Zero-sized elements need only a count. All pointers are traced.
const (
	chanClosed = 0
	ChanLen    = 4
	ChanCap    = 8
	chanHead   = 12
	recvQueue  = 16
	sendQueue  = 24
	chanEmpty  = 32
	chanData   = 40
)

func makeChan(capacity, empty uint32) uint32 {
	if capacity > 0x7fffffff || empty == 0 && capacity > (heapMax-chanData-heapHeader)/8 {
		store(fault, faultMakeChan)
		return 0
	}
	size := uint32(chanData)
	if empty == 0 {
		size += capacity * 8
	}
	c := alloc(size)
	store(c+ChanCap, capacity)
	store(c+chanEmpty, empty)
	store(c+channelBubble, currentBubble())
	return c
}

func channelAllowed(c uint32) bool {
	if bubble := load(c + channelBubble); bubble != 0 && bubble != currentBubble() {
		store(fault, faultBubbleChannel)
		return false
	}
	return true
}

// One record holds a whole operation, even for a multi-way select.
// Each case embeds a list node. Ordinary sends and receives use one case.
// The shuffle permutes indices only, preserving SSA order for the results.
const (
	CommCount  = 0
	CommIndex  = 4
	CommStatus = 8
	commTask   = 12
	CommHeader = 16

	caseGroup   = 8
	CaseChannel = 12
	CaseSend    = 16
	caseOrder   = 20
	CaseValue   = 24
	CaseBytes   = 32

	commPending = 0
	CommOK      = 1
	commClosed  = 2
	commPanic   = 3
	commSent    = 4
	selectSeed  = 140
)

// Stage the cases in traced shadow memory. Ordinary sends, receives and
// polls need no heap allocation. A very large select can fall back to a
// single rooted heap record. Zero asks the emitter to skip the operands
// when resuming a previously completed operation.
func beginComm(n uint32) uint32 {
	if load(Phase) == Resuming {
		return 0
	}
	size := CommHeader + n*CaseBytes
	var op uint32
	base, limit := load(heapShadow), shadowEnd()
	if base <= limit && size <= (limit-base)/2 {
		op = enterFrame(size)
	} else {
		op = alloc(size)
		store(enterFrame(4), op)
	}
	store(op+CommCount, n)
	return op
}

// Only parked or yielding operations need to outlive the current frame.
// The caller sets the owner of each queue node after promotion.
func saveComm(task, op uint32) uint32 {
	if op < load(heapBase) {
		size := CommHeader + load(op+CommCount)*CaseBytes
		buf := load(task + taskBuffer)
		store(task+taskBuffer, 0)
		if buf == 0 || load(buf-heapHeader)&^7 < size+heapHeader+profileFooter() {
			buf = alloc(size)
		}
		move(buf, op, size)
		op = buf
	}
	store(op+commTask, task)
	store(task+taskComm, op)
	counter := load(task+taskOwner) + channelWaits
	store(counter, load(counter)+1)
	store(Phase, Yielding)
	return op
}

func caseAt(op, i uint32) uint32 {
	return op + CommHeader + i*CaseBytes
}

func caseQueue(node uint32) uint32 {
	c := load(node + CaseChannel)
	if load(node+CaseSend) != 0 {
		return c + sendQueue
	}
	return c + recvQueue
}

// A private xorshift stream keeps runs reproducible without importing
// entropy. Rejection avoids modulo bias for non-power-of-two case counts.
func pick(n uint32) uint32 {
	x := load(selectSeed)
	if x == 0 {
		x = 0x61c88647
	}
	for {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		if x <= ^uint32(0)-^uint32(0)%n {
			store(selectSeed, x)
			return x % n
		}
	}
}

func shuffle(op, count uint32) {
	for i := uint32(0); i < count; i++ {
		j := uint32(0)
		if i != 0 {
			j = pick(i + 1)
		}
		node := caseAt(op, i)
		store(node+caseGroup, op)
		other := caseAt(op, j)
		store(node+caseOrder, load(other+caseOrder))
		store(other+caseOrder, i)
	}
}

// Remove every registration, including duplicate cases and cases on
// other channels. No task runs between claiming one case and cancellation.
func cancelWait(op uint32) {
	n := load(op + CommCount)
	for i := uint32(0); i < n; i++ {
		node := caseAt(op, i)
		if load(node+CaseChannel) != 0 {
			unlinkNode(caseQueue(node), node)
		}
	}
}

func commitCase(node, status uint32) {
	op := load(node + caseGroup)
	store(op+CommIndex, (node-op-CommHeader)/CaseBytes)
	store(op+CommStatus, status)
}

func completeWait(node, status uint32) {
	op := load(node + caseGroup)
	cancelWait(op)
	commitCase(node, status)
	if task := load(op + commTask); task != 0 {
		wake(task)
	}
}

func closeChan(c uint32) {
	if c == 0 {
		store(fault, faultCloseNil)
		return
	}
	if !channelAllowed(c) {
		return
	}
	if load(c+chanClosed) != 0 {
		store(fault, faultCloseClosed)
		return
	}
	store(c+chanClosed, 1)
	// Receivers can only be parked on an empty channel. Buffered
	// elements stay in place until a subsequent receive drains them.
	for load(c+recvQueue) != 0 {
		completeWait(load(c+recvQueue), commClosed)
	}
	for load(c+sendQueue) != 0 {
		completeWait(load(c+sendQueue), commPanic)
	}
}

func trySend(c, node uint32) bool {
	if load(c+chanClosed) != 0 {
		commitCase(node, commPanic)
		return true
	}
	if recv := load(c + recvQueue); recv != 0 {
		move(recv+CaseValue, node+CaseValue, 8)
		completeWait(recv, CommOK)
	} else {
		n, capacity := load(c+ChanLen), load(c+ChanCap)
		if n == capacity {
			return false
		}
		if load(c+chanEmpty) == 0 {
			i := (load(c+chanHead) + n) % capacity
			move(c+chanData+8*i, node+CaseValue, 8)
		}
		store(c+ChanLen, n+1)
	}
	commitCase(node, commSent)
	return true
}

func tryRecv(c, node uint32) bool {
	send := load(c + sendQueue)
	n := load(c + ChanLen)
	if n != 0 {
		// On a full ring the next waiting sender owns the just-freed
		// slot. A later non-blocking send cannot overtake that sender.
		if load(c+chanEmpty) == 0 {
			i := load(c + chanHead)
			slot := c + chanData + 8*i
			move(node+CaseValue, slot, 8)
			if send != 0 {
				move(slot, send+CaseValue, 8)
			} else {
				zero(slot, 8)
			}
			store(c+chanHead, (i+1)%load(c+ChanCap))
		}
		if send == 0 {
			store(c+ChanLen, n-1)
		}
	} else if send != 0 {
		move(node+CaseValue, send+CaseValue, 8)
	} else if load(c+chanClosed) != 0 {
		commitCase(node, commClosed)
		return true
	} else {
		return false
	}
	if send != 0 {
		completeWait(send, commSent)
	}
	commitCase(node, CommOK)
	return true
}

func selectCases(op, blocking uint32) {
	n := load(op + CommCount)
	// A one-case nonblocking receive often finds an open, empty channel.
	// Neither shuffle nor selection changes the seed in this case. Keep
	// channelTick and the normal resume path for fairness.
	if n == 1 && blocking == 0 && load(op+CommHeader+CaseSend) == 0 {
		c := load(op + CommHeader + CaseChannel)
		if c == 0 || load(c+channelBubble) == 0 && load(c+chanClosed) == 0 && load(c+ChanLen) == 0 && load(c+sendQueue) == 0 {
			store(op+CommIndex, ^uint32(0))
			return
		}
	}
	for i := uint32(0); i < n; i++ {
		if c := load(caseAt(op, i) + CaseChannel); c != 0 && !channelAllowed(c) {
			return
		}
	}
	store(op+CommIndex, ^uint32(0)) // default
	shuffle(op, n)
	for i := uint32(0); i < n; i++ {
		node := caseAt(op, load(caseAt(op, i)+caseOrder))
		c := load(node + CaseChannel)
		if c == 0 {
			continue
		}
		if load(node+CaseSend) != 0 {
			if trySend(c, node) {
				return
			}
		} else if tryRecv(c, node) {
			return
		}
	}
	if blocking == 0 {
		return
	}
	task := load(ActiveTask)
	if task != 0 {
		op = saveComm(task, op)
		store(task+taskMode, load(task+taskMode)|parked)
	}
	// Publish only after checking all cases, so a select cannot rendezvous
	// with its own send even if the same channel occurs multiple times.
	for i := uint32(0); i < n; i++ {
		node := caseAt(op, load(caseAt(op, i)+caseOrder))
		if load(node+CaseChannel) != 0 {
			store(node+caseGroup, op)
			appendNode(caseQueue(node), node)
		}
	}
	if task != 0 {
		return
	}
	// A synchronous caller must finish now. The shadow frame roots the
	// result even if the peer unlinks it and triggers GC before returning.
	nextReady := uint32(0)
	for load(op+CommStatus) == commPending {
		nextReady = runReadyShared(nextReady)
		if nextReady == 0 {
			trap() // deadlock: synchronous entries cannot await external events
		}
	}
}

// Even a loop polling select with default or reading a closed channel
// must eventually give a competing task a turn. Count completed operations
// only. A yielding task retains its already committed result for resume.
func channelTick(op uint32) {
	task := load(ActiveTask)
	queue := ownerQueue()
	counter := task + taskTicks
	if task == 0 {
		if load(queue+readyList) == 0 {
			return
		}
		counter = queue + rootTicks
	}
	if load(counter) < channelQuantum-1 {
		store(counter, load(counter)+1)
		return
	}
	store(counter, 0)
	if task == 0 {
		runReady(queue)
	} else {
		saveComm(task, op)
		wake(task)
	}
}

// On resume the winning peer has already transferred the value. Do not
// probe the channels again or repeat a send, even if the buffer changed.
func communicate(op, blocking uint32) uint32 {
	if load(Phase) == Resuming {
		task := load(ActiveTask)
		op = load(task + taskComm)
		store(task+taskComm, 0)
		// The emitter consumes this temporary result before the next call.
		// Copy small operations to the same shadow scratch space used for
		// immediate handoffs, then release all channel and element roots.
		size := CommHeader + load(op+CommCount)*CaseBytes
		base, limit := load(heapShadow), shadowEnd()
		if size <= 1024 && base <= limit && size <= limit-base {
			move(base, op, size)
			zero(op, size)
			store(task+taskBuffer, op)
			op = base
		}
		counter := load(task+taskOwner) + channelWaits
		store(counter, load(counter)-1)
		store(Phase, 0)
	} else {
		selectCases(op, blocking)
		if load(fault) == 0 && load(Phase) != Yielding && load(op+CommStatus) != commPanic {
			channelTick(op)
		}
		if op < load(heapBase) {
			store(heapShadow, op)
		} else {
			store(heapShadow, load(heapShadow)-4)
		}
	}
	if load(op+CommStatus) == commPanic {
		store(fault, faultSendClosed)
	}
	return op
}
