package exec

// WebEntry is the extra source file for guests that run inside a browser
// host. Include it when precompiling those guests on another platform.
const WebEntry = `package main
import "github.com/go-wyvern/go2wasm/exec"
func Go2WasmStart(){exec.Register(main)}
`

// WebAssembly invokes the registration export synchronously. Calling main
// later from Go allows it to suspend without blocking the JS callback.
var registering *func()

// Register passes the guest entry point to the host during instantiation.
func Register(main func()) {
	if registering == nil || *registering != nil || main == nil {
		panic("exec: invalid guest registration")
	}
	*registering = main
}

func registerGuest(start func()) (entry func()) {
	if registering != nil {
		panic("exec: nested guest registration")
	}
	registering = &entry
	defer func() { registering = nil }()
	start()
	return entry
}
