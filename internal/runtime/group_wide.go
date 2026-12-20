//go:build go2wasm_wide

package runtime

// Larger linked modules trade a larger shared table and fewer generations
// per group for 4095 callback slots. The number of live guests is unchanged.
const GroupSize = 4096
