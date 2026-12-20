// Package wasm encodes WebAssembly modules directly in binary form.
package wasm

// Function is one Wasm function before section encoding.
type Function struct {
	Module                  string // import module for a standalone service, otherwise use ImportFrom
	Export                  string // import name for Imports, empty for a private definition
	ReExport                bool   // also expose the import under its original name
	Params, Results, Locals []byte
	Code                    Buf // instruction stream including the final end
}

// Module numbers each imported function before all defined functions. Its
// type index is the same as its absolute function index. A guest imports and
// re-exports its host's memory and table. Other modules define their own.
type Module struct {
	ImportFrom     string // host module name for a guest, otherwise empty
	Imports        []Function
	Functions      []Function
	Types          []Function // signatures for call_indirect
	Tail           int        // late functions with signatures following Types
	MemoryPages    int        // initial memory pages, zero for memory-free modules
	MaxMemoryPages int        // optional linked memory maximum in the host contract
	TableSize      int        // fixed funcref table capacity, zero to omit the table
	Globals        int        // private mutable i32 globals initialized to zero
	Start          *int       // absolute function index to call at instantiation
	Declared       []int      // absolute function indices used by ref.func
	Data           []byte     // passive literals relocated when attaching a module
	Contract       []byte
}

// Optional standalone host services use function imports only. They
// never replace the standalone module's own memory or table.
const (
	ExternModule = "go2wasm.extern"
	JSModule     = "go2wasm.js"
	FSModule     = "go2wasm.fs"
	RandomModule = "go2wasm.random"
	JSCallback   = "__go2wasm_js_callback"
	ServiceStart = "__go2wasm_start"
)

const (
	PageSize       = 64 << 10
	MaxMemoryPages = 16384 // 1 GiB
	// Legacy v4 guests require hosts with a maximum of 256 MiB.
	LinkedMemoryPages = 4096
	MemoryName        = "memory"
	TableName         = "__indirect_function_table"
	ContractName      = "go2wasm.link"
)
