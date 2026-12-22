package wasm

import "bytes"

// ShareBodies preserves separate functions, exports and table slots for
// identical generated wrappers. A direct forwarding call uses the existing
// signature, with no address or type index renumbering.
func ShareBodies(m *Module) {
	seen := make(map[string]int)
	for i := range m.Functions {
		f := &m.Functions[i]
		if len(f.Code) < 32 || len(f.Code) <= 6*len(f.Params)+7 {
			continue
		}
		j, found := seen[string(f.Code)]
		if !found {
			seen[string(f.Code)] = i
			continue
		}
		g := &m.Functions[j]
		if !bytes.Equal(f.Params, g.Params) || !bytes.Equal(f.Results, g.Results) || !bytes.Equal(f.Locals, g.Locals) {
			continue
		}
		var code Buf
		for id := range f.Params {
			code.Op(LocalGet)
			code.Index(id)
		}
		code.Op(Call)
		code.Index(len(m.Imports) + j)
		code.Op(End)
		f.Code, f.Locals = code, nil
	}
}
