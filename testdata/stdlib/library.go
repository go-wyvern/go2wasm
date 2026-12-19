// Package stdlib exercises the same library calls in native Go and Wasm.
package stdlib

import (
	"bufio"
	"bytes"
	"cmp"
	"container/heap"
	"container/list"
	"container/ring"
	"encoding/ascii85"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"go/version"
	"hash"
	"hash/adler32"
	"hash/crc64"
	"hash/fnv"
	"io"
	"iter"
	"maps"
	"math/cmplx"
	"path"
	"regexp"
	"regexp/syntax"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/scanner"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Fold arbitrary byte sequences into a single scalar Wasm result.
func fold(s string) uint32 {
	var n uint32
	for i := 0; i < len(s); i++ {
		n = n*31 + uint32(s[i])
	}
	return n
}

func Text() uint32 {
	var b strings.Builder
	for word := range strings.FieldsSeq(" Go\t世界   wasm ") {
		b.WriteString(strings.ToUpper(word))
		b.WriteRune('!')
	}
	buf := bytes.ReplaceAll([]byte(b.String()), []byte("!"), []byte("/"))
	return fold(string(bytes.TrimRight(buf, "/")))
}

func Unicode() uint32 {
	s := string(utf16.Decode(utf16.Encode([]rune("π🚀字"))))
	if !utf8.ValidString(s) || !unicode.IsLetter('字') {
		return 0
	}
	return fold(s) + uint32(utf8.RuneCountInString(s)) + uint32(unicode.ToUpper('π'))
}

func Collections() uint32 {
	x := map[int]int{3: 5, 1: 3, 7: 2}
	y := maps.Clone(x)
	y[1]++
	a := slices.Sorted(maps.Keys(y))
	// Ensure Insert must account for the input aliasing the shifted tail.
	a = slices.Grow(a, 1)
	a = slices.Insert(a, 0, a[2:]...)
	sort.Ints(a)
	var n uint32
	for _, k := range a {
		n = n*10 + uint32(y[k])
	}
	return n + uint32(cmp.Compare(y[1], x[1])) + uint32(sort.SearchInts(a, 7))
}

func Iterators() uint32 {
	next, stop := iter.Pull2(slices.All([]int{4, 7, 11}))
	defer stop()
	var n uint32
	for range 2 {
		i, v, ok := next()
		if !ok {
			return 0
		}
		n = n*10 + uint32(i+v)
	}
	return n
}

type problem string

func (p problem) Error() string { return string(p) }

func Errors() uint32 {
	err := errors.Join(errors.New("first"), nil, io.EOF, problem("last"))
	var got problem
	if !errors.Is(err, io.EOF) || !errors.As(err, &got) {
		return 0
	}
	return fold(err.Error()) + fold(got.Error())
}

func Streams() uint32 {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	if _, err := io.Copy(w, strings.NewReader("go\nwasm\n")); err != nil || w.Flush() != nil {
		return 0
	}
	s := bufio.NewScanner(&buf)
	var n uint32
	for s.Scan() {
		n = n*7 + fold(s.Text())
	}
	if s.Err() != nil {
		return 0
	}
	return n
}

func Numbers() uint32 {
	n, err := strconv.ParseInt("-0x700", 0, 32)
	x, floatErr := strconv.ParseFloat("3.125e-1", 64)
	if err != nil || floatErr != nil {
		return 0
	}
	return fold(strconv.FormatInt(n, 16) + strconv.FormatFloat(x, 'g', -1, 64))
}

func Paths() uint32 {
	name := path.Join("/a", "../b", "c.go")
	if ok, err := path.Match("/b/*.go", name); err != nil || !ok {
		return 0
	}
	return fold(name + path.Ext(name))
}

func Encodings() uint32 {
	buf := binary.BigEndian.AppendUint32(nil, 0x01020304)
	buf = binary.AppendVarint(buf, -1000)
	out := make([]byte, ascii85.MaxEncodedLen(len(buf)))
	n := ascii85.Encode(out, buf)
	a := base32.StdEncoding.EncodeToString(buf)
	b := base64.RawStdEncoding.EncodeToString(buf)
	c := hex.EncodeToString(buf)
	return fold(a + b + c + string(out[:n]))
}

func Complex() uint32 {
	z := complex(3.0, 4.0)
	return uint32(cmplx.Abs(z)*100 + real(cmplx.Sqrt(z))*10 + imag(cmplx.Conj(z)))
}

func Synchronization() uint32 {
	var wg sync.WaitGroup
	var once sync.Once
	var mu sync.Mutex
	var value uint32
	for range 3 {
		wg.Go(func() {
			once.Do(func() { value = 10 })
			mu.Lock()
			value++
			mu.Unlock()
		})
	}
	wg.Wait()
	return value
}

func ReadWriteLock() uint32 {
	var rw sync.RWMutex
	r := rw.RLocker()
	r.Lock()
	if !rw.TryRLock() || rw.TryLock() {
		return 0
	}
	started, locked, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		close(started)
		rw.Lock()
		close(locked)
		<-release
		rw.Unlock()
	}()
	<-started
	r.Unlock()
	rw.RUnlock()
	<-locked
	if rw.TryRLock() || rw.TryLock() {
		return 0
	}

	// Queue both readers and another writer before releasing the lock.
	var wg sync.WaitGroup
	waiting := make(chan struct{}, 3)
	results := make(chan uint32, 3)
	for range 2 {
		wg.Go(func() {
			waiting <- struct{}{}
			rw.RLock()
			results <- 1
			rw.RUnlock()
		})
	}
	wg.Go(func() {
		waiting <- struct{}{}
		rw.Lock()
		results <- 10
		rw.Unlock()
	})
	for range 3 {
		<-waiting
	}
	close(release)
	wg.Wait()
	if !rw.TryLock() {
		return 0
	}
	rw.Unlock()
	return <-results + <-results + <-results
}

func Condition() uint32 {
	var mu sync.Mutex
	var wg sync.WaitGroup
	c := sync.NewCond(&mu)
	started := make(chan struct{}, 2)
	ready := false
	var n uint32
	for range 2 {
		wg.Go(func() {
			mu.Lock()
			started <- struct{}{}
			for !ready {
				c.Wait()
			}
			n++
			mu.Unlock()
		})
	}
	<-started
	<-started
	mu.Lock()
	ready = true
	c.Signal()
	c.Broadcast()
	mu.Unlock()
	wg.Wait()
	return n
}

func Once() uint32 {
	var n uint32
	v := sync.OnceValue(func() uint32 { n++; return n })
	a := v() + v()
	boom := sync.OnceFunc(func() { n++; panic(n) })
	call := func() (p uint32) {
		defer func() { p = recover().(uint32) }()
		boom()
		return
	}
	return 100*a + 10*call() + call()
}

func SharedMap() uint32 {
	var m sync.Map
	if v, loaded := m.LoadOrStore(nil, nil); loaded || v != nil {
		return 0
	}
	if v, loaded := m.LoadOrStore(nil, 1); !loaded || v != nil {
		return 0
	}
	if !m.CompareAndSwap(nil, nil, 5) || m.CompareAndDelete(nil, 3) {
		return 0
	}
	if v, ok := m.Swap(nil, 4); !ok || v != 5 || !m.CompareAndDelete(nil, 4) {
		return 0
	}
	var wg sync.WaitGroup
	m.Store("key", 0)
	for range 3 {
		wg.Go(func() {
			for {
				v, _ := m.Load("key")
				if m.CompareAndSwap("key", v, v.(int)+1) {
					return
				}
			}
		})
	}
	wg.Wait()
	total, ok := m.LoadAndDelete("key")
	if !ok {
		return 0
	}
	m.Store(1, 2)
	m.Store(3, 4)
	var n uint32
	m.Range(func(k, v any) bool {
		n += uint32(k.(int) + v.(int))
		m.Delete(k)
		return true
	})
	m.Store("a", 1)
	m.Store("b", 2)
	m.Range(func(k, v any) bool { n++; return false })
	m.Clear()
	if _, ok := m.Load("a"); ok {
		return 0
	}
	return n + 100*uint32(total.(int))
}

type queue []int

func (q queue) Len() int           { return len(q) }
func (q queue) Less(i, j int) bool { return q[i] < q[j] }
func (q queue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)        { *q = append(*q, x.(int)) }
func (q *queue) Pop() any {
	i := len(*q) - 1
	v := (*q)[i]
	*q = (*q)[:i]
	return v
}

func Containers() uint32 {
	q := queue{9, 1, 4}
	heap.Init(&q)
	r := ring.New(2)
	r.Next().Value = heap.Pop(&q)
	l := list.New()
	l.PushFront(r.Prev().Value)
	return uint32(l.Front().Value.(int)*10 + heap.Pop(&q).(int))
}

func Binary() uint32 {
	s := []int16{-123, 0, 1000}
	var b bytes.Buffer
	if err := binary.Write(&b, binary.BigEndian, s); err != nil {
		return 0
	}
	out := make([]int16, 3)
	if err := binary.Read(&b, binary.BigEndian, out); err != nil || !slices.Equal(s, out) {
		return 0
	}
	data, err := binary.Append(nil, binary.LittleEndian, uint64(12345))
	if err != nil || len(data) != binary.Size(uint64(1)) {
		return 0
	}
	var v uint64
	if _, err = binary.Decode(data, binary.LittleEndian, &v); err != nil {
		return 0
	}
	if _, err = binary.Encode(data, binary.BigEndian, v); err != nil {
		return 0
	}
	return uint32(binary.BigEndian.Uint64(data))
}
func Records() uint32 {
	rows, err := csv.NewReader(strings.NewReader("Go,\"a,b\"\nπ,2\n")).ReadAll()
	if err != nil {
		return 0
	}
	var out bytes.Buffer
	if csv.NewWriter(&out).WriteAll(rows) != nil {
		return 0
	}
	block, rest := pem.Decode(pem.EncodeToMemory(&pem.Block{Type: "RECORDS", Bytes: out.Bytes()}))
	if block == nil || len(rest) != 0 || block.Type != "RECORDS" {
		return 0
	}
	return fold(string(block.Bytes))
}
func Checksums() uint32 {
	b := []byte("hello, 世界")
	var h hash.Hash32 = fnv.New32a()
	h.Write(b)
	return h.Sum32() ^ adler32.Checksum(b) ^ uint32(crc64.Checksum(b, crc64.MakeTable(crc64.ISO)))
}
func Patterns() uint32 {
	const pattern = `\p{L}+\d+`
	tree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil || tree.Op != syntax.OpConcat {
		return 0
	}
	r := regexp.MustCompile(pattern)
	matches := r.FindAllString("x3 π42 中文1", -1)
	if len(matches) != 3 {
		return 0
	}
	return fold(strings.Join(matches, ":"))
}
func Parse() uint32 {
	var s scanner.Scanner
	s.Init(strings.NewReader("hello := 42"))
	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 4, 1, ' ', 0)
	for t := s.Scan(); t != scanner.EOF; t = s.Scan() {
		io.WriteString(w, s.TokenText()+"\t"+scanner.TokenString(t)+"\n")
	}
	if w.Flush() != nil || s.ErrorCount != 0 {
		return 0
	}
	return fold(b.String())
}
func Durations() uint32 {
	if !version.IsValid("go1.26.1") || version.Compare("go1.26.0", "go1.26rc2") <= 0 {
		return 0
	}
	d, err := time.ParseDuration("1h30m0.500s")
	if err != nil || d.Round(time.Second) != 90*time.Minute+time.Second {
		return 0
	}
	xs := []int{2, 1, 8}
	less := func(i, j int) bool { return xs[i] < xs[j] }
	sort.SliceStable(xs, less)
	if !sort.SliceIsSorted(xs, less) {
		return 0
	}
	return fold(d.String()) + uint32(d.Milliseconds())
}
