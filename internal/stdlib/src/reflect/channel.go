//go:build ignore

package reflect

import "unsafe"

// Reuse the compiled channel helpers. Each reflected channel is also a
// normal Go channel with the same buffer, wait queues and close state.
func makeChan(capacity int, empty bool) unsafe.Pointer
func closeChan(channel unsafe.Pointer)
func selectChannels(cases []channelCase, blocking bool) (int, bool)

// Match the 32-byte case layout in internal/runtime/channels.go. The
// scheduler works on a private copy, replacing elem with its shuffle index.
// Our copy keeps the receive type even if a peer changes the caller's slice.
type channelCase struct {
	_       [3]uint32
	channel unsafe.Pointer
	send    uint32
	elem    *rtype
	value   uint64
}

func MakeChan(typ Type, buffer int) Value {
	t := typ.(*rtype)
	t.check(Chan)
	if t.ChanDir() != BothDir {
		panic("reflect.MakeChan: unidirectional channel type")
	}
	if buffer < 0 {
		panic("reflect.MakeChan: negative buffer size")
	}
	p := makeChan(buffer, t.elem.size == 0)
	return Value{typ: t, ptr: unsafe.Pointer(&p)}
}

func (v Value) channel(dir ChanDir) unsafe.Pointer {
	v.typ.check(Chan)
	if v.ro {
		panic("reflect: inaccessible channel")
	}
	if v.typ.ChanDir()&dir == 0 {
		if dir == RecvDir {
			panic("reflect: receive from send-only channel")
		}
		panic("reflect: send on recv-only channel")
	}
	return v.pointer()
}

func (v Value) Close() { closeChan(v.channel(SendDir)) }

func (c *channelCase) sender(ch, x Value) {
	c.channel = ch.channel(SendDir)
	c.send = 1
	putSlot(unsafe.Pointer(&c.value), 0, ch.typ.elem, x)
}

func (c *channelCase) receiver(ch Value) {
	c.channel = ch.channel(RecvDir)
	c.elem = ch.typ.elem
}

func (c *channelCase) received(ok bool) Value {
	// Closed channels and buffered zero-sized elements have no payload.
	if !ok || c.elem.size == 0 {
		return Zero(c.elem)
	}
	return fromSlot(c.elem, unsafe.Pointer(&c.value))
}

func (v Value) Send(x Value)         { v.send(x, true) }
func (v Value) TrySend(x Value) bool { return v.send(x, false) }

func (v Value) send(x Value, blocking bool) bool {
	var cases [1]channelCase
	cases[0].sender(v, x)
	i, _ := selectChannels(cases[:], blocking)
	return i == 0
}

func (v Value) Recv() (Value, bool)    { return v.recv(true) }
func (v Value) TryRecv() (Value, bool) { return v.recv(false) }

func (v Value) recv(blocking bool) (Value, bool) {
	var cases [1]channelCase
	cases[0].receiver(v)
	i, ok := selectChannels(cases[:], blocking)
	if i < 0 {
		return Value{}, false
	}
	return cases[0].received(ok), ok
}

type SelectDir int

const (
	_ SelectDir = iota
	SelectSend
	SelectRecv
	SelectDefault
)

type SelectCase struct {
	Dir  SelectDir
	Chan Value
	Send Value
}

func Select(cases []SelectCase) (chosen int, recv Value, recvOK bool) {
	if len(cases) > 65536 {
		panic("reflect.Select: too many cases (max 65536)")
	}
	// Leave defaults and disabled cases at their original indices with
	// nil channel pointers. Validate all operands before touching a queue.
	fallback := -1
	ops := make([]channelCase, len(cases))
	for i, c := range cases {
		switch c.Dir {
		case SelectDefault:
			if fallback >= 0 || c.Chan.IsValid() || c.Send.IsValid() {
				panic("reflect.Select: invalid default")
			}
			fallback = i
		case SelectSend:
			if c.Chan.IsValid() {
				ops[i].sender(c.Chan, c.Send)
			}
		case SelectRecv:
			if c.Send.IsValid() {
				panic("reflect.Select: receive case has Send value")
			}
			if c.Chan.IsValid() {
				ops[i].receiver(c.Chan)
			}
		default:
			panic("reflect.Select: invalid Dir")
		}
	}
	chosen, recvOK = selectChannels(ops, fallback < 0)
	if chosen < 0 {
		return fallback, Value{}, false
	}
	if ops[chosen].send == 0 {
		recv = ops[chosen].received(recvOK)
	}
	return
}
