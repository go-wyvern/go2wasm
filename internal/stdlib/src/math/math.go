//go:build ignore

// Private declarations lower to Wasm instructions. Public wrappers also work
// as first-class function values and do not depend on a host math library.
package math

func float32bits(float32) uint32
func float32frombits(uint32) float32
func float64bits(float64) uint64
func float64frombits(uint64) float64
func abs(float64) float64
func ceil(float64) float64
func floor(float64) float64
func trunc(float64) float64
func nearest(float64) float64
func sqrt(float64) float64
func copysign(float64, float64) float64

func Float32bits(x float32) uint32     { return float32bits(x) }
func Float32frombits(x uint32) float32 { return float32frombits(x) }
func Float64bits(x float64) uint64     { return float64bits(x) }
func Float64frombits(x uint64) float64 { return float64frombits(x) }
func Abs(x float64) float64            { return abs(x) }
func Ceil(x float64) float64           { return ceil(x) }
func Floor(x float64) float64          { return floor(x) }
func Trunc(x float64) float64          { return trunc(x) }
func RoundToEven(x float64) float64    { return nearest(x) }
func Sqrt(x float64) float64           { return sqrt(x) }
func Copysign(x, y float64) float64    { return copysign(x, y) }
