//go:build ignore

package metrics

import "runtime"

// Only advertise metrics with a corresponding counter in the Wasm runtime.
var descriptions = []Description{
	{Name: "/gc/cycles/automatic:gc-cycles", Description: "Automatic collections.", Kind: KindUint64, Cumulative: true},
	{Name: "/gc/cycles/forced:gc-cycles", Description: "Forced collections.", Kind: KindUint64, Cumulative: true},
	{Name: "/gc/cycles/total:gc-cycles", Description: "Completed collections.", Kind: KindUint64, Cumulative: true},
	{Name: "/gc/heap/allocs:bytes", Description: "Total bytes allocated.", Kind: KindUint64, Cumulative: true},
	{Name: "/gc/heap/allocs:objects", Description: "Heap allocations.", Kind: KindUint64, Cumulative: true},
	{Name: "/gc/heap/frees:bytes", Description: "Reclaimed bytes.", Kind: KindUint64, Cumulative: true},
	{Name: "/gc/heap/frees:objects", Description: "Reclaimed allocations.", Kind: KindUint64, Cumulative: true},
	{Name: "/gc/heap/objects:objects", Description: "Current heap object count.", Kind: KindUint64, Cumulative: false},
	{Name: "/memory/classes/heap/free:bytes", Description: "Unused heap bytes.", Kind: KindUint64, Cumulative: false},
	{Name: "/memory/classes/heap/objects:bytes", Description: "Allocated heap bytes.", Kind: KindUint64, Cumulative: false},
	{Name: "/memory/classes/heap/stacks:bytes", Description: "Reserved shadow stack bytes.", Kind: KindUint64, Cumulative: false},
	{Name: "/memory/classes/other:bytes", Description: "Other linear memory.", Kind: KindUint64, Cumulative: false},
	{Name: "/memory/classes/total:bytes", Description: "Total linear memory.", Kind: KindUint64, Cumulative: false},
	{Name: "/sched/gomaxprocs:threads", Description: "Execution parallelism.", Kind: KindUint64, Cumulative: false},
	{Name: "/sched/goroutines:goroutines", Description: "Current goroutines.", Kind: KindUint64, Cumulative: false},
}

func All() []Description { return descriptions }

func Read(samples []Sample) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	for i := range samples {
		s := &samples[i]
		var n uint64
		switch s.Name {
		case "/gc/cycles/automatic:gc-cycles":
			n = uint64(m.NumGC - m.NumForcedGC)
		case "/gc/cycles/forced:gc-cycles":
			n = uint64(m.NumForcedGC)
		case "/gc/cycles/total:gc-cycles":
			n = uint64(m.NumGC)
		case "/gc/heap/allocs:bytes":
			n = m.TotalAlloc
		case "/gc/heap/allocs:objects":
			n = m.Mallocs
		case "/gc/heap/frees:bytes":
			n = m.TotalAlloc - m.Alloc
		case "/gc/heap/frees:objects":
			n = m.Frees
		case "/gc/heap/objects:objects":
			n = m.HeapObjects
		case "/memory/classes/heap/free:bytes":
			n = m.HeapIdle
		case "/memory/classes/heap/objects:bytes":
			n = m.HeapAlloc
		case "/memory/classes/heap/stacks:bytes":
			n = m.StackSys
		case "/memory/classes/other:bytes":
			n = m.OtherSys
		case "/memory/classes/total:bytes":
			n = m.Sys
		case "/sched/gomaxprocs:threads":
			n = uint64(runtime.GOMAXPROCS(0))
		case "/sched/goroutines:goroutines":
			n = uint64(runtime.NumGoroutine())
		default:
			s.Value = Value{}
			continue
		}
		s.Value = Value{kind: KindUint64, scalar: n}
	}
}
