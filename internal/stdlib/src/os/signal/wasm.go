//go:build ignore

package signal

// Go's runtime/os_wasm.go sets _NSIG to zero. Preserve the same bounds
// check as runtime.signal_ignored on targets without an ignored mask.
func signalIgnored(s int) bool {
	const nSig = 0
	var ignored [(nSig + 31) / 32]uint32
	return ignored[s/32]&(1<<uint(s&31)) != 0
}
