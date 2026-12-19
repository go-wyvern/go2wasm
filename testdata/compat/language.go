// Package compat supplies deterministic probes compiled both by Go and by
// go2wasm. Exported probes take no arguments and return one Wasm i32.
// Avoid address order, map iteration order, scheduler order and the host
// word size so the same programs can serve as their own reference.
package compat

var initial = dependency + 1
var dependency = int32(20)

func init() { initial *= 2 }

func Initialization() int32 { return initial }

func Constants() int32 {
	const (
		first = 1 << iota
		_
		third
		hex = 0x1.8p+2
	)
	return first + third + hex + 0b1_001 + 0o12 + '世'
}

func ShortCircuit() int32 {
	var n int32
	mark := func() bool { n++; return n > 1 }
	if mark() && mark() || mark() || mark() {
		return n
	}
	return -1
}

func NarrowArithmetic() int32 {
	var a int8 = 120
	var b uint16 = 65535
	a += 10
	b += 2
	return int32(a) + int32(b)
}

func WideArithmetic() int32 {
	a := int64(-1 << 63)
	b := int64(-1)
	var count uint64 = 1 << 32
	if a/b != a || a%b != 0 || a>>count != -1 || uint64(a)<<count != 0 {
		return -1
	}
	return int32(uint64(a) >> 61)
}

func BitClear() int32 {
	var mask uint32 = 0xff
	mask &^= 1<<2 | 1<<4
	return int32(^uint8(mask) ^ 1)
}

func FloatConversion() int32 {
	x := float64(-37.875)
	f := float32(x) / 2
	return int32(f)*100 + int32(x)
}

func ComplexNumbers() int32 {
	x, y := float32(4), float32(3)
	z := complex128(complex(x, y))
	z = z * (2 - 1i) / (1 + 1i)
	return int32(real(z)*10 + imag(z)*2)
}

func BuiltinBounds() int32 {
	a, b, c := int32(3), int32(-5), int32(8)
	if min("a", "abc", "b") != "a" {
		return -1
	}
	return max(a, b, c) - min(a, b, c)
}

func ParallelAssignments() int32 {
	a, b, c := int32(1), int32(2), int32(3)
	for range 5 {
		a, b, c = b, c, a
	}
	arr := [2]int32{a, b}
	i := 0
	i, arr[i] = 1, c
	return arr[0]*10 + arr[i]
}

func LabeledControl() int32 {
	var n int32
outer:
	for i := int32(0); i < 5; i++ {
		for j := int32(0); j < 4; j++ {
			switch {
			case i == 3:
				break outer
			case j == 2:
				continue outer
			case i == 1:
				n += 10
				fallthrough
			default:
				n += j
			}
		}
	}
	return n
}

func Goto() int32 {
	n := int32(9)
again:
	n *= 2
	if n < 60 {
		goto again
	}
	return n
}

func SwitchInit() int32 {
	switch x := Initialization(); x % 5 {
	case 0, 1:
		return x
	case 2, 3:
		return 2 * x
	default:
		return -1
	}
}

func LoopBindings() int32 {
	var fs []func() int32
	for i := int32(0); i < 4; i++ {
		fs = append(fs, func() int32 { return i })
	}
	var total int32
	for _, f := range fs {
		total = total*10 + f()
	}
	return total
}

func RangeBindings() int32 {
	var ptrs []*int32
	for _, v := range []int32{1, 2, 3} {
		ptrs = append(ptrs, &v)
	}
	return *ptrs[0]*100 + *ptrs[1]*10 + *ptrs[2]
}

func enumerate(yield func(int32, int32) bool) {
	for i := int32(1); i <= 5; i++ {
		if !yield(i, i*i) {
			return
		}
	}
}

func RangeFunction() int32 {
	var sum int32
	for k, v := range enumerate {
		if k == 2 {
			continue
		}
		if k == 4 {
			break
		}
		sum += v
	}
	return sum
}

func RangeReturn() int32 {
	for k, v := range enumerate {
		if k == 3 {
			return v
		}
	}
	return 0
}

func RangeString() int32 {
	var sum int32
	for i, r := range "A水\xffࠀ" {
		sum += int32(i)*10 + r
	}
	return sum
}

func ConvertedStrings() int32 {
	data := []byte("go")
	text := string(data)
	data[1] = 'x'
	runes := []rune("水🌱")
	if text != "go" || string(runes) != "水🌱" || string(rune(-1)) != "�" {
		return 0
	}
	return int32(len(runes)*10 + len(string(runes)))
}

func NewExpression() int32 {
	var n int32 = 4
	p := new(n + 1)
	n++
	*p += n
	return *p
}

func SliceToArray() int32 {
	s := []int32{2, 3, 5}
	a := [2]int32(s)
	b := (*[2]int32)(s)
	b[0] += s[2]
	return a[0]*10 + s[0]
}

func SharedBacking() int32 {
	a := [...]int32{2: 30, 3: 40}
	s := a[1:2:3]
	t := append(s, 7)
	u := append(t, 9)
	u[0] = 12
	return a[1] + a[2]*10 + a[3] + int32(cap(t))
}

func Overlap() int32 {
	a := []int32{1, 2, 3, 4}
	n := copy(a[1:], a)
	a = append(a, a[1:3]...)
	clear(a[1:3])
	return int32(n)*100 + a[1]*1000 + a[3]*10 + a[5]
}

func ByteCopy() int32 {
	data := append([]byte{'a'}, "bc"...)
	n := copy(data[1:], "de")
	if string(data) != "ade" {
		return -1
	}
	return int32(n)
}

func ArrayRange() int32 {
	a := [...]int32{1, 2, 3}
	var sum int32
	for i, v := range a {
		a[2] = 9
		sum += int32(i) + v
	}
	for _, v := range &a {
		sum += v
	}
	return sum
}

type record struct {
	X int32 `json:"x"`
}
type other struct {
	X int32 `json:"other"`
}

func TaggedStructs() int32 {
	r := record{X: 11}
	p := (*other)(&r)
	o := other(r)
	p.X++
	return o.X*10 + r.X
}

func AggregateComparison() int32 {
	type key struct {
		Tag string
		P   [2]int32
		V   any
	}
	a := key{Tag: "xy", P: [2]int32{3, 4}, V: record{2}}
	b := a
	if a != b {
		return 0
	}
	b.P[1]++
	if a == b {
		return 1
	}
	return a.P[1]*10 + b.P[1]
}

func MapOperations() int32 {
	m := map[[2]int32]int32{{1, 2}: 4, {3, 4}: 5}
	m[[2]int32{1, 2}]++
	var sum int32
	for k, v := range m {
		sum += k[0] + v
		delete(m, k)
	}
	if _, ok := m[[2]int32{1, 2}]; ok {
		return -1
	}
	m[[2]int32{}] = 8
	clear(m)
	return sum + int32(len(m))
}

func NilValues() int32 {
	var p *int32
	var s []int32
	var m map[int32]int32
	var f func()
	var ch chan int32
	var a any
	if p != nil || s != nil || m != nil || f != nil || ch != nil || a != nil {
		return -1
	}
	clear(s)
	delete(m, 0)
	return int32(len(s)+cap(ch)) + m[0]
}

type counter int32

func (c counter) Read() int32  { return int32(c) }
func (c *counter) Add(n int32) { *c += counter(n) }

type reader interface{ Read() int32 }
type embedded struct{ counter }

func MethodValues() int32 {
	c := counter(4)
	old, add := c.Read, c.Add
	add(3)
	return old()*10 + counter.Read(c)
}

func PromotedMethods() int32 {
	v := embedded{counter: 5}
	(*embedded).Add(&v, 3)
	var r reader = &v
	f := r.Read
	v.Add(2)
	return f()*10 + embedded.Read(v)
}

func TypeSwitch() int32 {
	var sum int32
	for _, item := range []any{nil, counter(5), int32(3), "hello", true} {
		switch x := item.(type) {
		case nil:
			sum++
		case reader:
			sum += x.Read()
		case int32:
			sum += x * 10
		case string, bool:
			sum += 2
		default:
			return -1
		}
	}
	return sum
}

func TypedNil() int32 {
	var c *counter
	var r reader = c
	if r == nil {
		return -1
	}
	x, ok := r.(*counter)
	if !ok || x != nil {
		return -2
	}
	_, ok = r.(counter)
	if ok {
		return -3
	}
	return 1
}

type integer interface{ ~int32 | ~int64 }
type pair[T any] struct{ A, B T }
type alias[T any] = pair[T]

func (p pair[T]) Last() T     { return p.B }
func sum[T integer](a, b T) T { return a + b }

func GenericAlias() int32 {
	p := alias[counter]{3, 4}
	q := sum[int64](1<<36, 2)
	return int32(sum(p.A, p.Last())) + int32(q)
}

func apply[T any](v T, f func(T) T) T { return f(v) }
func double[T integer](v T) T         { return v + v }

func GenericFunctionValue() int32 {
	return apply(int32(21), double)
}

func wrap[T any](v T) any {
	type local struct{ Value T }
	return local{v}
}

func GenericIdentity() int32 {
	if wrap(int32(1)) == wrap(int64(1)) {
		return -1
	}
	if wrap(int32(1)) != wrap(int32(1)) {
		return -2
	}
	return 1
}

func fold(xs ...int32) int32 {
	if xs == nil {
		return 9
	}
	var n int32
	for _, v := range xs {
		n = n*10 + v
	}
	return n
}

func Variadic() int32 {
	empty := []int32{}
	s := []int32{3, 4}
	return fold(1, 2) + fold(s...) + fold() + fold(empty...)
}

func resultPair() (int32, int32) { return 6, 7 }
func TupleCalls() int32 {
	return sum(resultPair())
}

func RecursiveClosure() int32 {
	var f func(int32) int32
	f = func(n int32) int32 {
		if n < 2 {
			return 1
		}
		return n * f(n-1)
	}
	return f(5)
}

func NamedResult() (n int32) {
	for i := int32(0); i < 3; i++ {
		defer func(v int32) { n = n*10 + v }(i)
	}
	return 1
}

func Recovery() (result int32) {
	defer func() {
		if x, ok := recover().(counter); ok {
			result = x.Read()
		}
	}()
	panic(counter(42))
}

func send(out chan<- int32) {
	defer close(out)
	for i := int32(1); i <= 5; i++ {
		out <- i
	}
}

func ChannelRange() int32 {
	ch := make(chan int32, 2)
	go send(ch)
	var sum int32
	for v := range ch {
		sum += v
	}
	return sum
}

func ChannelSelect() int32 {
	var disabled chan int32
	ch := make(chan int32)
	go func() { ch <- 42 }()
	select {
	case v := <-ch:
		return v
	case <-disabled:
		return -1
	}
}

// Nested shift counts may retain an untyped integer or rune in Go SSA.
func NestedShift() int32 {
	x := 1
	return int32(x<<(1<<x) + x<<('\x01'<<x) + x<<((1+0i)<<x))
}
