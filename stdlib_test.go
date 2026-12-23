package go2wasm_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	_ "embed"
	"fmt"
	randv2 "math/rand/v2"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm"
	"github.com/go-wyvern/go2wasm/testdata/stdlib"
)

func TestCompilePortablePackages(t *testing.T) {
	abc := []byte("abc")
	long := bytes.Repeat(abc, 50)
	mac := hmac.New(crypto.SHA3_256.New, long)
	mac.Write(abc)
	key, err := hkdf.Key(sha3.New256, long, abc, "context", 42)
	if err != nil {
		t.Fatal(err)
	}
	derived, err := pbkdf2.Key(sha256.New, "password", long, 2, 48)
	if err != nil {
		t.Fatal(err)
	}
	pcg := randv2.NewPCG(1, 2)
	stream := randv2.NewChaCha8([32]byte{42})
	for range 127 {
		stream.Uint64()
	}
	for _, tc := range []struct{ name, src, want string }{
		{"maphash", `package main
import "hash/maphash"
func main() {
	seed:=maphash.MakeSeed()
	var h maphash.Hash
	h.SetSeed(seed)
	h.WriteString("abc")
	h.Write([]byte("def"))
	println(h.Sum64()==maphash.String(seed,"abcdef"))
	type pair struct { A int; B string }
	p:=pair{12,"abc"}
	h.Reset()
	maphash.WriteComparable(&h,p)
	println(h.Sum64()==maphash.Comparable(seed,p))
}`, "true\ntrue\n"},
		{"signal", `package main
import ("context"; "os"; "os/signal"; "syscall")
func main() {
	println(os.Interrupt==syscall.SIGINT,os.Kill==syscall.SIGKILL)
	c:=make(chan os.Signal,1)
	signal.Notify(c,os.Interrupt)
	signal.Ignore(os.Interrupt)
	signal.Reset()
	signal.Stop(c)
	ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt)
	println(ctx.Err()==nil)
	stop()
	println(ctx.Err()==context.Canceled)
	defer func(){println(recover()!=nil)}()
	signal.Ignored(os.Interrupt)
}`, "true true\ntrue\ntrue\ntrue\n"},
		{"coverage", `package main
import ("bytes";"runtime/coverage")
func main() {
	var b bytes.Buffer
	println(coverage.WriteMeta(nil).Error())
	println(coverage.WriteCounters(nil).Error())
	println(coverage.WriteMeta(&b).Error())
	println(coverage.WriteCounters(&b).Error())
	println(coverage.WriteMetaDir(".").Error()==coverage.WriteMeta(&b).Error())
	println(coverage.WriteCountersDir(".").Error())
	println(coverage.ClearCounters().Error(),b.Len())
}`, `error: nil writer in WriteMeta
error: nil writer in WriteCounters
error: no meta-data available (binary not built with -cover?)
WriteCounters invoked for program built with -covermode=<invalid> (please use -covermode=atomic)
true
WriteCountersDir invoked for program built with -covermode=<invalid> (please use -covermode=atomic)
program not built with -cover 0
`},
		{"slog", `package main
import ("bytes"; "encoding/json"; "log"; "log/slog"; "testing/slogtest")
func main(){
	var b bytes.Buffer
	log.SetOutput(&b)
	log.SetFlags(0)
	slog.Info("hello","id",42)
	print(b.String())
	b.Reset()
	err:=slogtest.TestHandler(slog.NewJSONHandler(&b,nil),func() []map[string]any{
		var records []map[string]any
		for _,line:=range bytes.Split(bytes.TrimSpace(b.Bytes()),[]byte{'\n'}) {
			var record map[string]any
			if err:=json.Unmarshal(line,&record);err!=nil {panic(err)}
			records=append(records,record)
		}
		return records
	})
	if err!=nil {panic(err)}
}`, "INFO hello id=42\n"},
		{"user", `package main
import ("os";"os/user")
func main(){
	if err:=os.MkdirAll("/etc",0755);err!=nil {panic(err)}
	if err:=os.WriteFile("/etc/passwd",[]byte("sam:x:42:9:Sam:/home/sam:/bin/sh\n"),0644);err!=nil {panic(err)}
	if err:=os.WriteFile("/etc/group",[]byte("users:x:9:sam\n"),0644);err!=nil {panic(err)}
	u,err:=user.Lookup("sam")
	if err!=nil {panic(err)}
	g,err:=user.LookupGroupId(u.Gid)
	if err!=nil {panic(err)}
	println(u.Uid,u.HomeDir,g.Name)
}`, "42 /home/sam users\n"},
		{"wasm_platform", `package main
import ("plugin"; _ "runtime/race"; "time"; _ "time/tzdata")
func main(){
	_,err:=plugin.Open("native.so")
	println(err.Error())
	loc,err:=time.LoadLocation("America/New_York")
	if err!=nil {panic(err)}
	for _,month:=range []time.Month{time.January,time.July} {
		name,offset:=time.Date(2025,month,1,12,0,0,0,loc).Zone()
		println(name,offset)
	}
}`, "plugin: not implemented\nEST -18000\nEDT -14400\n"},
		{"randv2", `package main
import "math/rand/v2"
func main(){
	pcg:=rand.NewPCG(1,2)
	r:=rand.NewChaCha8([32]byte{42})
	for range 127 { r.Uint64() }
	data,err:=r.MarshalBinary()
	if err!=nil { panic(err) }
	var other rand.ChaCha8
	if err:=other.UnmarshalBinary(data); err!=nil { panic(err) }
	x:=r.Uint64()
	if x!=other.Uint64() || rand.IntN(7)>=7 { panic("state") }
	println(pcg.Uint64(),x)
}`, fmt.Sprintf("%d %d\n", pcg.Uint64(), stream.Uint64())},
		{"sql", `package main
import ("context"; "database/sql"; "database/sql/driver"; "errors"; "io")
type db struct{}
type rows struct{ done bool }
func (db) Open(string)(driver.Conn,error){ return db{},nil }
func (db) Close()error { return nil }
func (db) Begin()(driver.Tx,error){ return nil,errors.New("no transactions") }
func (db) Prepare(string)(driver.Stmt,error){ return nil,errors.New("no statements") }
func (db) QueryContext(ctx context.Context, q string, args []driver.NamedValue)(driver.Rows,error){
	if q!="select ?" || args[0].Value!=int64(42) { return nil,errors.New("query") }
	return new(rows),nil
}
func (*rows) Columns()[]string {return []string{"number","name"}}
func (*rows) Close()error {return nil}
func (r *rows) Next(values []driver.Value) error {
	if r.done { return io.EOF }
	r.done=true
	values[0],values[1]=int64(42),nil
	return nil
}
func main(){
	sql.Register("memory",db{})
	c,err:=sql.Open("memory","")
	if err!=nil { panic(err) }
	defer c.Close()
	var number int
	var name sql.NullString
	if err:=c.QueryRow("select ?",42).Scan(&number,&name); err!=nil { panic(err) }
	println(number,name.Valid,c.Stats().InUse)
}`, "42 false 0\n"},
		{"cipher", `package main
import ("bytes"; "crypto/aes"; "crypto/cipher"; "crypto/des"; "encoding/hex"; "fmt")
func decode(s string) []byte {
	b,err:=hex.DecodeString(s)
	if err!=nil {panic(err)}
	return b
}
func check(c cipher.Block, err error, p []byte) {
	if err!=nil {panic(err)}
	buf:=make([]byte,len(p))
	c.Encrypt(buf,p)
	fmt.Printf("%x\n",buf)
	c.Decrypt(buf,buf)
	if !bytes.Equal(buf,p) {panic("block round trip")}
}
func main() {
	a,err:=aes.NewCipher(decode("000102030405060708090a0b0c0d0e0f"))
	check(a,err,decode("00112233445566778899aabbccddeeff"))
	d,err:=des.NewCipher(decode("133457799bbcdff1"))
	check(d,err,decode("0123456789abcdef"))
	block,err:=aes.NewCipher(make([]byte,16))
	if err!=nil {panic(err)}
	g,err:=cipher.NewGCM(block)
	if err!=nil {panic(err)}
	p,nonce:=make([]byte,16),make([]byte,12)
	sealed:=g.Seal(nil,nonce,p,nil)
	fmt.Printf("%x\n",sealed)
	sealed[0]^=1
	if _,err=g.Open(nil,nonce,sealed,nil); err==nil {panic("accepted altered ciphertext")}
	random,err:=cipher.NewGCMWithRandomNonce(block)
	if err!=nil {panic(err)}
	sealed=random.Seal(nil,nil,p,nil)
	got,err:=random.Open(nil,nil,sealed,nil)
	if err!=nil || !bytes.Equal(got,p) {panic("random nonce round trip")}
}`, "69c4e0d86a7b0430d8cdb78070b4c55a\n85e813540f0ab405\n0388dace60b6a392f328c2b971b2fe78ab6e47d42cec13bdf53a67b21257bddf\n"},
		{"macs", `package main
import ("bytes"; "crypto"; "crypto/hkdf"; "crypto/hmac"; "crypto/pbkdf2"; "crypto/sha256"; "crypto/sha3"; "fmt")
func main() {
	b:=[]byte("abc")
	long:=bytes.Repeat(b,50)
	fmt.Printf("%x %x\n",sha3.Sum256(long),sha3.SumSHAKE128(b,32))
	m:=hmac.New(crypto.SHA3_256.New,long)
	m.Write(b)
	tag:=m.Sum(nil)
	m.Reset()
	m.Write(b)
	if !hmac.Equal(m.Sum(nil),tag) || hmac.Equal(tag,b) {panic("invalid MAC")}
	k,err:=hkdf.Key(sha3.New256,long,b,"context",42)
	if err!=nil {panic(err)}
	d,err:=pbkdf2.Key(sha256.New,"password",long,2,48)
	if err!=nil {panic(err)}
	fmt.Printf("%x %x %x\n",tag,k,d)
}`, fmt.Sprintf("%x %x\n%x %x %x\n", sha3.Sum256(long), sha3.SumSHAKE128(abc, 32), mac.Sum(nil), key, derived)},
		{"subtle", `package main
import ("crypto/subtle"; "crypto/rc4"; "fmt")
func main() {
	src, dst := []byte{1,2,3,4,5}, make([]byte,5)
	subtle.WithDataIndependentTiming(func(){ subtle.ConstantTimeCopy(1,dst,src) })
	if subtle.ConstantTimeCompare(dst,src)!=1 || subtle.ConstantTimeLessOrEq(1,1)!=1 ||
		subtle.ConstantTimeSelect(0,4,7)!=7 || subtle.ConstantTimeEq(4,-4)!=0 { panic("compare") }
	if subtle.XORBytes(dst,src,dst)!=5 || subtle.ConstantTimeCompare(dst,src)!=0 || subtle.ConstantTimeByteEq(dst[4],0)!=1 { panic("xor") }
	c,err:=rc4.NewCipher([]byte("Key"))
	if err!=nil { panic(err) }
	p:=[]byte("Plaintext")
	c.XORKeyStream(p,p)
	fmt.Printf("%x\n",p)
}`, "bbf316e8d940af0ad3\n"},
		{"hashes", `package main
import ("crypto"; "crypto/sha1"; "crypto/sha256"; "crypto/sha512"; "fmt"; "os")
func main() {
	b:=[]byte("abc")
	fmt.Printf("%x %x %x\n", sha1.Sum(b), sha256.Sum256(b), sha512.Sum512(b))
	for _, id:=range []crypto.Hash{crypto.SHA1, crypto.SHA224, crypto.SHA256, crypto.SHA384, crypto.SHA512, crypto.SHA512_224, crypto.SHA512_256} {
		if !id.Available() {panic("missing registration")}
		h:=id.New()
		for i:=0; i<50; i++ {h.Write(b)}
		fmt.Printf("%x\n", h.Sum(nil))
	}
	os.Setenv("GODEBUG","fips140=on")
	defer func(){ if recover()==nil { panic("accepted unsupported FIPS mode") } }()
	sha256.Sum256(b)
}`, fmt.Sprintf("%x %x %x\n%x\n%x\n%x\n%x\n%x\n%x\n%x\n",
			sha1.Sum(abc), sha256.Sum256(abc), sha512.Sum512(abc),
			sha1.Sum(long), sha256.Sum224(long), sha256.Sum256(long), sha512.Sum384(long),
			sha512.Sum512(long), sha512.Sum512_224(long), sha512.Sum512_256(long))},
		{"numbers", `package main
import ("crypto/md5"; "encoding/hex"; "fmt"; "math/big")
func main(){
	v := new(big.Int).Lsh(big.NewInt(1),100)
	d := big.NewRat(22,7)
	f := new(big.Float).SetPrec(160).SetRat(d)
	fmt.Println(v.String(),f.Text('f',5))
	h:=md5.New()
	h.Write([]byte("a"))
	h.Write([]byte("bc"))
	fmt.Println(hex.EncodeToString(h.Sum(nil)))
}`, "1267650600228229401496703205376 3.14286\n900150983cd24fb0d6963f7d28e17f72\n"},
		{"syntax", `package main
import ("go/ast"; "go/scanner"; "go/token")
func main(){
	fs:=token.NewFileSet()
	file:=fs.AddFile("x.go",-1,4)
	var s scanner.Scanner
	s.Init(file,[]byte("x+20"),nil,0)
	pos,tok,name:=s.Scan()
	if tok!=token.IDENT || file.Offset(pos)!=0 { panic("identifier") }
	lhs:=ast.NewIdent(name)
	lhs.NamePos=pos
	opPos,op,_:=s.Scan()
	numPos,kind,text:=s.Scan()
	expr:=&ast.BinaryExpr{X:lhs, Op:op, OpPos:opPos, Y:&ast.BasicLit{ValuePos:numPos,Kind:kind,Value:text}}
	n:=0
	ast.Inspect(expr,func(node ast.Node)bool { if node!=nil {n++}; return true })
	println(n,lhs.Name,op.String(),file.Offset(expr.End()))
}`, "3 x + 4\n"},
		{"filesystem", `package main
import ("errors";"io";"io/ioutil";"os";"path/filepath";"syscall")
func main(){
	base,err:=ioutil.TempDir("","files-")
	if err!=nil {panic(err)}
	defer os.RemoveAll(base)
	for _,s:=range []string{"z","a"} {
		if err:=ioutil.WriteFile(filepath.Join(base,s),[]byte(s),0600);err!=nil{panic(err)}
	}
	list,err:=ioutil.ReadDir(base)
	if err!=nil||len(list)!=2||list[0].Name()!="a"{panic("listing")}
	f,err:=os.Open(base)
	if err!=nil {panic(err)}
	defer f.Close()
	names,_:=f.Readdirnames(1)
	files,_:=f.Readdir(1)
	_,err=f.ReadDir(1)
	if err!=io.EOF {panic("cursor")}
	pattern:=filepath.Join(base,"[az]")
	found,err:=filepath.Glob(pattern)
	if err!=nil {panic(err)}
	println(names[0],files[0].Name(),len(found),errors.Is(syscall.Kill(syscall.Getpid(),syscall.SIGINT),errors.ErrUnsupported))
}`, "a z 2 true\n"},
		{"testing", `package main
import ("testing";"os")
var saved *int
func check(t *testing.T) {
	order:=0
	ok:=t.Run("nested",func(t *testing.T){
		t.Cleanup(func(){order*=2})
		t.Cleanup(func(){order++})
		t.Setenv("NAME","child")
		defer func(){order=4}()
		t.SkipNow()
		t.Error("unreachable")
	})
	if !ok||order!=10||os.Getenv("NAME")!="" { t.Fatal("nested cleanup",ok,order) }
	n:=testing.AllocsPerRun(100,func(){saved=new(int)})
	if n!=1 {t.Errorf("allocs: %v",n)}
}
func main(){testing.Main(nil,[]testing.InternalTest{{Name:"case",F:check}},nil,nil)}
`, "PASS\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			e := go2wasm.New()
			e.Output = &output
			m, err := e.Compile("main.go", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.Call(t.Context(), m, "main"); err != nil || output.String() != tc.want {
				t.Fatalf("got %q, want %q, error %v", output.String(), tc.want, err)
			}
		})
	}
}

//go:embed testdata/stdlib/library.go
var librarySource string

func TestLibraryCompatibility(t *testing.T) {
	m := gcModule(t, librarySource)
	for _, probe := range []struct {
		name   string
		native func() uint32
	}{
		{"Binary", stdlib.Binary},
		{"Records", stdlib.Records},
		{"Checksums", stdlib.Checksums},
		{"Patterns", stdlib.Patterns},
		{"Parse", stdlib.Parse},
		{"Durations", stdlib.Durations},
		{"Text", stdlib.Text},

		{"Unicode", stdlib.Unicode},
		{"Collections", stdlib.Collections},
		{"Iterators", stdlib.Iterators},
		{"Errors", stdlib.Errors},
		{"Streams", stdlib.Streams},
		{"Numbers", stdlib.Numbers},
		{"Paths", stdlib.Paths},
		{"Encodings", stdlib.Encodings},
		{"Complex", stdlib.Complex},
		{"Synchronization", stdlib.Synchronization},
		{"ReadWriteLock", stdlib.ReadWriteLock},
		{"Condition", stdlib.Condition},
		{"Once", stdlib.Once},
		{"SharedMap", stdlib.SharedMap},
		{"Containers", stdlib.Containers},
	} {
		t.Run(probe.name, func(t *testing.T) {
			want := probe.native()
			if want == 0 {
				t.Fatal("native reference failed")
			}
			gcCheck(t, m, probe.name, uint64(want))
		})
	}
}

func TestPortableLibraryIO(t *testing.T) {
	m := gcModule(t, `package probe
import ("encoding/binary"; "os")
func Links() bool {
    if os.Mkdir("/tmp/d",0700)!=nil || os.Symlink("d","/tmp/dir")!=nil ||
        os.Symlink("../file","/tmp/dir/link")!=nil { return false }
    name:="/tmp/dir/link"
    if _,err:=os.Stat(name); !os.IsNotExist(err) { return false }
    if os.WriteFile(name,[]byte("hello"),0600)!=nil { return false }
    d,err:=os.Readlink("/tmp/d/link")
    if err!=nil || d!="../file" { return false }
    st,err:=os.Stat(name)
    if err!=nil || st.Name()!="link" || !st.Mode().IsRegular() {return false}
    st,err=os.Lstat(name)
    if err!=nil || st.Mode()&os.ModeSymlink==0 {return false}
    if _,err:=os.OpenFile(name,os.O_CREATE|os.O_EXCL,0600); !os.IsExist(err) {return false}
    if os.Remove(name)!=nil || os.Symlink("loop","/tmp/loop")!=nil {return false}
    if _,err:=os.Stat("/tmp/loop"); err==nil {return false}
    b,err:=os.ReadFile("/tmp/file")
    return err==nil && string(b)=="hello"
}
func Directories() bool {
    os.Clearenv()
    if _,err:=os.UserCacheDir();err==nil {return false}
    os.Setenv("HOME","/home/user")
    if p,err:=os.UserCacheDir();err!=nil || p!="/home/user/.cache" {return false}
    if p,err:=os.UserConfigDir();err!=nil || p!="/home/user/.config" {return false}
    os.Setenv("XDG_CACHE_HOME","/tmp/cache")
    os.Setenv("XDG_CONFIG_HOME","relative")
    if p,err:=os.UserCacheDir();err!=nil || p!="/tmp/cache" {return false}
    _,err:=os.UserConfigDir()
    return err!=nil
}
func Packed() bool {
    type record struct { Tag byte; _ uint16; Vector [2]int32; Temp float64 }
    x:=record{Tag:5,Vector:[2]int32{-1,42},Temp:3.5}
    data,err:=binary.Append(nil,binary.BigEndian,x)
    if err!=nil || binary.Size(x)!=19 || len(data)!=19 || data[0]!=5 || data[1]!=0 || data[2]!=0 || data[10]!=42 {return false}
    var y record
    n,err:=binary.Decode(data,binary.BigEndian,&y)
    return err==nil && n==len(data) && x==y && binary.Size(struct{ S string }{})==-1
}`)
	for _, name := range []string{"Links", "Directories", "Packed"} {
		gcCheck(t, m, name, 1)
	}
}

func TestPortableNetwork(t *testing.T) {
	m := gcModule(t, `package probe
import ("net"; "io"; "os"; "errors"; "time")
func Transfer() bool {
    l,err:=net.Listen("tcp6","[::1]:0")
    if err!=nil {return false}
    a:=l.Addr().String()
    if _,err=net.Listen("tcp",a);err==nil{return false}
    client,err:=net.Dial("tcp",a)
    if err!=nil{return false}
    defer client.Close()
    server,err:=l.Accept()
    if err!=nil{return false}
    defer server.Close()
    if server.RemoteAddr().String()!=client.LocalAddr().String(){return false}
    if l.Close()!=nil {return false}
    if _,err=l.Accept();!errors.Is(err,net.ErrClosed){return false}
    if _,err=net.Dial("tcp",a);err==nil{return false}
    go func(){client.Write([]byte("hello"))}()
    var b [5]byte
    if _,err=io.ReadFull(server,b[:]);err!=nil || string(b[:])!="hello"{return false}
    server.SetReadDeadline(time.Now())
    _,err=server.Read(b[:])
    if !errors.Is(err,os.ErrDeadlineExceeded){return false}
    if server.SetReadDeadline(time.Time{})!=nil{return false}
    go func(){client.Write([]byte("world"))}()
    _,err=io.ReadFull(server,b[:])
    return err==nil && string(b[:])=="world"
}
func Isolated() bool {
    if _,err:=net.Dial("tcp","192.0.2.1:80");!errors.Is(err,errors.ErrUnsupported){return false}
    if _,err:=net.Listen("tcp","example.invalid:80");!errors.Is(err,errors.ErrUnsupported){return false}
    _,network,err:=net.ParseCIDR("192.0.2.1/24")
    return err==nil && network.String()=="192.0.2.0/24" && network.Contains(net.ParseIP("192.0.2.9"))
}`)
	gcCheck(t, m, "Transfer", 1)
	gcCheck(t, m, "Isolated", 1)
}

func TestPortableStandardLibrary(t *testing.T) {
	for _, tc := range []struct{ name, program string }{
		{"metrics", `package main
import ("runtime"; "runtime/metrics")
func main() {
	var list []metrics.Sample
	for _, d := range metrics.All() {
		list = append(list, metrics.Sample{Name:d.Name})
	}
	list = append(list, metrics.Sample{Name:"/unknown:count"})
	metrics.Read(list)
	found := false
	for i, d := range metrics.All() {
		v := list[i].Value
		if v.Kind()!=d.Kind { panic(d.Name) }
		if d.Name=="/sched/goroutines:goroutines" {
			found = v.Uint64()==uint64(runtime.NumGoroutine())
		}
	}
	if !found || list[len(list)-1].Value.Kind()!=metrics.KindBad { panic("metrics") }
}`},
		{"public key", `package main
import ("crypto/rsa"; "crypto/x509"; "math/big")
func main(){
	p:=&rsa.PublicKey{N:big.NewInt(3233), E:17}
	b,err:=x509.MarshalPKIXPublicKey(p)
	if err!=nil { panic(err) }
	got,err:=x509.ParsePKIXPublicKey(b)
	if err!=nil || !p.Equal(got) {panic("round trip")}
	if _,err=x509.ParsePKIXPublicKey(append(b,0));err==nil {panic("trailing data")}
}`},
		{"template", `package main
import ("bytes"; "html/template"; "reflect")
type Text struct { Message string }
type Page struct { *Text }
func main() {
	if _,err:=reflect.ValueOf(Page{}).FieldByIndexErr([]int{0,0});err==nil {panic("nil embedded pointer")}
	var out bytes.Buffer
	t,err:=template.New("page").Parse("{{.Message}}")
	if err!=nil {panic(err)}
	err=t.Execute(&out,Page{&Text{"<go>"}})
	if err!=nil {panic(err)}
	if out.String()!="&lt;go&gt;" {panic(out.String())}
}`},
		{"source importer", `package main
import ("go/importer"; "go/token"; "go/types"; "os")
func main(){
	if err:=os.MkdirAll("/tmp/adder",0755);err!=nil {panic(err)}
	if err:=os.WriteFile("/tmp/adder/adder.go",[]byte("package adder; const Answer = 42"),0644);err!=nil {panic(err)}
	im:=importer.ForCompiler(token.NewFileSet(),"source",nil)
	p,err:=im.(types.ImporterFrom).ImportFrom("./adder","/tmp",0)
	if err!=nil {panic(err)}
	if p.Scope().Lookup("Answer").(*types.Const).Val().String()!="42" {panic("missing const")}
}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := go2wasm.New()
			b, err := e.Compile("main.go", []byte(tc.program))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if _, err := e.Call(ctx, b, "main"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Run the portable checker inside Wasm. In particular, the cached checks
// must not hide a new field or method on a different concrete receiver.
func TestPortableCheckerCallsAndPromotion(t *testing.T) {
	engine := go2wasm.New()
	mod, err := engine.Compile("check.go", []byte(`package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

type imports struct{ pkg *types.Package }

func (i imports) Import(string) (*types.Package, error) { return i.pkg, nil }

func main() {
	fs := token.NewFileSet()
	methods, impl := "", "package base; type S struct{};"
	for i := 0; i < 18; i++ {
		m := "M" + strconv.Itoa(i) + "()"
		methods += m + ";"
		impl += "func(*S) " + m + "{};"
	}
	file, err := parser.ParseFile(fs, "base.go", impl, 0)
	if err != nil {
		panic(err)
	}
	conf := types.Config{}
	base, err := conf.Check("base", fs, []*ast.File{file}, nil)
	if err != nil {
		panic(err)
	}
	conf.Importer = imports{base}
	decl := "package p; import \"base\"; type I interface{" + methods + "Own()};" +
		"type A struct{base.S}; func(*A)Own(){};type B struct{base.S; X int};func(*B)Own(){};" +
		"type C struct{base.S; M2 int};func(*C)Own(){};type D struct{base.S};func(*D)Own(int){};" +
		"type E struct{base.S};func(*E)Own(){};func(*E)M3(int){};" +
		"type F struct{base.S; Other};type Other struct{};func(Other)M2(){};func(*F)Own(){};" +
		"type G struct{base.S};func(G)Own(){};type H struct{*base.S};func(H)Own(){};" +
		"func accept(I){};func number(int){};func identity[T any](v T)T{return v};" +
		"func apply(f func(int)int,x int)int{return f(x)};func pair()(int,int){return 1,2};func many(...int){};" +
		"func test(){accept(&A{});accept(&B{});"
	test := func(expr, want string) {
		f, err := parser.ParseFile(fs, "p.go", decl+expr+"}", 0)
		if err != nil {
			panic(err)
		}
		_, err = conf.Check("p", fs, []*ast.File{f}, nil)
		if want == "" {
			if err != nil {
				panic(err)
			}
			return
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			panic(expr)
		}
	}
	test("accept(H{});number(apply(identity,42));many(pair());many([]int{1}...);many();number(identity[int](1))", "")
	test("var a A; a.M1(); a.M1(); p:=&a; p.M1(); p.M1()", "")
    test("var a A; a.M1(); A{}.M1()", "pointer method")
    test("s:=make([]int,1); s=append(s,2); number(cap(s)); number(len(s)); copy(s,s); clear(s); _=new(int); _=min(1,2); _=max(1,2); m:=map[int]int{}; delete(m,0); c:=make(chan int); close(c); _=real(complex(1,2))", "")
    test("number(len(1))", "invalid argument")
    test("accept(&C{})", "field")
	test("accept(&D{})", "wrong type for method Own")
	test("accept(&E{})", "wrong type for method M3")
	test("accept(&F{})", "ambiguous selector")
	test("accept(G{})", "pointer receiver")
	test("var _ uint8 = 255;var _ float32 = 1.1; var _ any = 123;var _ int = (1+2); many(1,2,3)", "")
	test("var _ uint8 = 256", "overflows")
	test("var _ uint8 = 1 << 9", "overflows")
	test("var n uint; var _ float64 = 1 << n", "must be integer")
	test("many(1,true)", "argument to many")
	test("many(pair()...)", "cannot use ... with")
	test("number(identity)", "cannot infer")
	test("number(true)", "argument to number")
	test("number()", "not enough arguments")
	test("number(1.5)", "argument to number")
	test("number(1,2)", "too many arguments")
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Call(t.Context(), mod, "main"); err != nil {
		t.Fatal(err)
	}
}

func TestPortableHTTP(t *testing.T) {
	// multipart.NewWriter obtains a random boundary through the SDK.
	e := go2wasm.New()
	module, err := e.Compile("http.go", []byte(`package main
import (
    "bufio"
    "bytes"
    "context"
    "io"
    "mime/multipart"
    "net/http"
    "net/http/cookiejar"
    "net/http/httptest"
    "net/http/httptrace"
    "net/http/httputil"
    "strings"
)
type loopback struct{}
func (loopback) RoundTrip(r *http.Request) (*http.Response,error) {
    rr:=httptest.NewRecorder()
    if r.URL.Path=="/from" {
        http.Redirect(rr,r,"/to",http.StatusFound)
    } else {
        rr.WriteString(r.URL.Path)
    }
    return rr.Result(),nil
}
func Client() bool {
    c:=http.Client{Transport:loopback{}}
    res,err:=c.Get("http://example.org/from")
    if err!=nil{return false}
    body,err:=io.ReadAll(res.Body)
    res.Body.Close()
    if err!=nil||string(body)!="/to"{return false}
    c.CheckRedirect=func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}
    res,err=c.Get("http://example.org/from")
    if err!=nil||res.StatusCode!=302{return false}
    res.Body.Close()
    _,err=http.Get("http://example.org/")
    return err!=nil
}
func Request() bool {
    var fields int
    trace:=&httptrace.ClientTrace{WroteHeaderField:func(name string,values []string){fields++}}
    ctx:=httptrace.WithClientTrace(context.Background(),trace)
    req,err:=http.NewRequestWithContext(ctx,"POST","http://example.org/user/n?item=3",strings.NewReader("v=25"))
    if err!=nil{return false}
    req.Header.Set("content-type","application/x-www-form-urlencoded")
    req.SetBasicAuth("me","pw")
    var msg bytes.Buffer
    if err:=req.Write(&msg);err!=nil||fields==0{return false}
    req,err=http.ReadRequest(bufio.NewReader(&msg))
    if err!=nil{return false}
    u,p,ok:=req.BasicAuth()
    return ok && u=="me" && p=="pw" && req.FormValue("v")=="25" && req.FormValue("item")=="3"
}
func Handler() bool {
    mux:=http.NewServeMux()
    mux.HandleFunc("GET /user/{name}",func(w http.ResponseWriter,r *http.Request) {
        http.SetCookie(w,&http.Cookie{Name:"sid",Value:"123",Path:"/user"})
        w.Header().Set("X-Test","yes")
        w.WriteHeader(http.StatusCreated)
        io.WriteString(w,r.PathValue("name"))
    })
    r:=httptest.NewRequest("GET","http://example.org/user/pat",nil)
    rr:=httptest.NewRecorder()
    mux.ServeHTTP(rr,r)
    res:=rr.Result()
    dump,err:=httputil.DumpResponse(res,true)
    if err!=nil||!strings.HasSuffix(string(dump),"pat"){return false}
    b,err:=io.ReadAll(res.Body)
    if err!=nil||res.StatusCode!=201||res.Header.Get("x-test")!="yes"||string(b)!="pat"{return false}
    jar,err:=cookiejar.New(nil)
    if err!=nil{return false}
    jar.SetCookies(r.URL,res.Cookies())
    c:=jar.Cookies(r.URL)
    if len(c)!=1||c[0].Value!="123"{return false}
    r.URL.Path="/other"
    return len(jar.Cookies(r.URL))==0
}
func Multipart() bool {
    var body bytes.Buffer
    writer:=multipart.NewWriter(&body)
    if writer.WriteField("k","value")!=nil{return false}
    file,err:=writer.CreateFormFile("file","hello.txt")
    if err!=nil{return false}
    if _,err:=io.WriteString(file,"hello");err!=nil||writer.Close()!=nil{return false}
    m,err:=http.NewRequest("POST","http://example.org/",&body)
    if err!=nil{return false}
    m.Header.Set("Content-Type",writer.FormDataContentType())
    if m.FormValue("k")!="value"{return false}
    f,h,err:=m.FormFile("file")
    if err!=nil{return false}
    defer f.Close()
    b,err:=io.ReadAll(f)
    return err==nil && h.Filename=="hello.txt" && string(b)=="hello"
}
func main(){
    if !Client(){panic("client")}
    if !Request(){panic("request")}
    if !Handler(){panic("handler")}
    if !Multipart(){panic("multipart")}
}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := e.Call(ctx, module, "main"); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPClientTransportPolicy(t *testing.T) {
	const source = `package main
import (
    "context"
    "errors"
    "io"
    "net/http"
    "net/url"
    "strings"
    "time"
)
type transport func(*http.Request) (*http.Response, error)
func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
type body struct { io.Reader; closed *int }
func (b *body) Close() error { (*b.closed)++; return nil }
func response(req *http.Request, status int, location string, closed *int) *http.Response {
    h := make(http.Header)
    if location != "" { h.Set("Location", location) }
    return &http.Response{StatusCode: status, Header: h, Request: req, Body: &body{strings.NewReader("ok"), closed}}
}
func CheckRedirects() bool {
    calls, closed, checked := 0, 0, 0
    client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response,error) {
        calls++
        if calls == 1 {
            if r.Method != "POST" || r.URL.Path != "/start" { panic("initial request") }
            r.Body.Close()
            return response(r,302,"/done",&closed),nil
        }
        if r.Method != "GET" || r.Body != nil || r.Header.Get("Content-Type") != "" || r.Header.Get("Authorization") != "token" {
            panic("POST redirect policy")
        }
        return &http.Response{StatusCode:200,Header:make(http.Header),Request:r},nil
    }), CheckRedirect:func(r *http.Request, via []*http.Request) error {
        checked++
        if len(via)!=1 || via[0].URL.Path!="/start" || r.Response.StatusCode!=302 { panic("redirect history") }
        return nil
    }}
    req,_:=http.NewRequest("POST","https://a.test/start",strings.NewReader("payload"))
    req.Header.Set("Content-Type","text/plain")
    req.Header.Set("Authorization","token")
    resp,err:=client.Do(req)
    if err!=nil || calls!=2 || checked!=1 || closed!=1 || resp.Body==nil || req.Method!="POST" || req.Header.Get("Content-Type")!="text/plain" { return false }
    resp.Body.Close()

    calls=0
    client=&http.Client{Transport:transport(func(r *http.Request)(*http.Response,error){
        calls++
        data,_:=io.ReadAll(r.Body);r.Body.Close()
        if r.Method!="POST" || string(data)!="payload" { panic("307 body replay") }
        if calls==1 { return response(r,307,"/done",&closed),nil }
        return response(r,200,"",&closed),nil
    })}
    req,_=http.NewRequest("POST","https://a.test/start",strings.NewReader("payload"))
    resp,err=client.Do(req)
    if err!=nil || calls!=2 { return false };resp.Body.Close()

    calls=0
    client=&http.Client{Transport:transport(func(r *http.Request)(*http.Response,error){
        calls++
        if calls>1 && (r.Header.Get("Authorization")!="" || r.Header.Get("Cookie")!="") { panic("sensitive redirect header") }
        if calls==1 { return response(r,302,"https://b.test/hop",&closed),nil }
        if calls==2 { return response(r,302,"http://a.test/done",&closed),nil }
        if r.Header.Get("Referer")!="" || r.Header.Get("X-Test")!="kept" { panic("redirect metadata") }
        return response(r,200,"",&closed),nil
    })}
    req,_=http.NewRequest("GET","https://a.test/start",nil)
    req.Header.Set("Authorization","token");req.Header.Set("Cookie","manual=yes");req.Header.Set("X-Test","kept")
    resp,err=client.Do(req)
    if err!=nil || calls!=3 { return false };resp.Body.Close()
    return true
}
func CheckRedirectErrors() bool {
    calls,closed:=0,0
    client:=&http.Client{Transport:transport(func(r *http.Request)(*http.Response,error){calls++;return response(r,302,"/again",&closed),nil}),CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
    resp,err:=client.Get("https://a.test/start")
    if err!=nil || calls!=1 || closed!=0 || resp.StatusCode!=302 { return false }
    resp.Body.Close()
    rejected:=errors.New("rejected")
    client.CheckRedirect=func(*http.Request,[]*http.Request)error{return rejected}
    resp,err=client.Get("https://a.test/start")
    var ue *url.Error
    if resp==nil || !errors.Is(err,rejected) || !errors.As(err,&ue) || closed!=2 { return false }
    client.CheckRedirect=nil
    _,err=client.Get("https://a.test/start")
    return err!=nil && calls==12
}
type jar struct { saved []*http.Cookie }
func (j *jar) Cookies(u *url.URL) []*http.Cookie { return j.saved }
func (j *jar) SetCookies(u *url.URL, c []*http.Cookie) { j.saved=c }
func CheckCookiesAndDefault() bool {
    j:=&jar{saved:[]*http.Cookie{{Name:"session",Value:"first"}}}
    calls,closed:=0,0
    client:=&http.Client{Jar:j,Transport:transport(func(r *http.Request)(*http.Response,error){
        calls++
        cookie,err:=r.Cookie("session")
        if err!=nil || cookie.Value!="first" { panic("jar cookies") }
        resp:=response(r,200,"",&closed);resp.Header.Set("Set-Cookie","session=second; Path=/");return resp,nil
    })}
    resp,err:=client.Get("https://a.test/start")
    if err!=nil || calls!=1 || len(j.saved)!=1 || j.saved[0].Value!="second" { return false };resp.Body.Close()
    _,err=http.Get("https://user:secret@a.test/")
    if !errors.Is(err,errors.ErrUnsupported) || strings.Contains(err.Error(),"secret") { return false }
    original:=http.DefaultTransport
    defer func(){http.DefaultTransport=original}()
    http.DefaultTransport=transport(func(r *http.Request)(*http.Response,error){return response(r,204,"",&closed),nil})
    resp,err=http.Head("https://a.test/")
    if err!=nil || resp.StatusCode!=204 { return false };resp.Body.Close()
    return true
}
func CheckTimeout() bool {
    client:=&http.Client{Timeout:time.Millisecond,Transport:transport(func(r *http.Request)(*http.Response,error){
        if r.Cancel==nil { panic("missing legacy cancellation") }
        <-r.Context().Done()
        return nil,r.Context().Err()
    })}
    _,err:=client.Get("https://a.test/")
    var ue *url.Error
    return errors.Is(err,context.DeadlineExceeded) && errors.As(err,&ue) && ue.Timeout()
}
`
	e := go2wasm.New()
	module, err := e.Compile("client.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"CheckRedirects", "CheckRedirectErrors", "CheckCookiesAndDefault", "CheckTimeout"} {
		t.Run(entry, func(t *testing.T) {
			got, err := e.Call(t.Context(), module, entry)
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("%s = %v, %v", entry, got, err)
			}
		})
	}
}

func TestPortableRPC(t *testing.T) {
	m := gcModule(t, `package probe
import ("net";"net/rpc";"net/rpc/jsonrpc")
type Calculator int
type Args struct{ A,B int }
func (Calculator) Add(a Args,out *int)error{ *out=a.A+a.B;return nil }
func check(json bool)bool{
    server:=rpc.NewServer()
    if err:=server.Register(Calculator(0));err!=nil{return false}
    a,b:=net.Pipe()
    var client *rpc.Client
    if json{
        go server.ServeCodec(jsonrpc.NewServerCodec(a))
        client=jsonrpc.NewClient(b)
    }else{
        go server.ServeConn(a)
        client=rpc.NewClient(b)
    }
    var n int
    if err:=client.Call("Calculator.Add",Args{12,30},&n);err!=nil{return false}
    return client.Close()==nil && n==42
}
func Gob()bool{return check(false)}
func JSON()bool{return check(true)}`)
	gcCheck(t, m, "Gob", 1)
	gcCheck(t, m, "JSON", 1)
}

func TestFormatAndScan(t *testing.T) {
	m := gcModule(t, `package probe
import (
    "fmt"
    "io"
    "os"
    "strings"
)
type custom int
func (custom) String() string { return "String fallback" }
func (x custom) Format(s fmt.State, verb rune) {
    switch verb {
    case 'C':
        fmt.Fprintf(s,"<%d>",int(x))
    case 'Q':
        panic("oops")
    default:
        io.WriteString(s,fmt.FormatString(s,verb))
    }
}
func Format() bool {
    x:=custom(7)
    return fmt.Sprint(x)=="%v" && fmt.Sprintf("%+ #08.3X",x)=="% +#08.3X" &&
        fmt.Sprintf("%*.*d",0,0,x)=="%0.0d" && fmt.Sprintf("%0*d",-7,x)=="%-7d" &&
        fmt.Sprintf("%C",x)=="<7>" && fmt.Sprintf("%Q",x)=="%!Q(PANIC=Format method: oops)"
}
type word string
func (w *word) Scan(s fmt.ScanState, verb rune) error {
    width,ok:=s.Width()
    if !ok || width!=3 || verb!='v' {return io.ErrUnexpectedEOF}
    b,err:=s.Token(true,nil)
    *w=word(b)
    return err
}
type tiny int8
func Scan() bool {
    var w word
    var r rune
    var x tiny
    var f float64
    n,err:=fmt.Sscanf("ab1中","%3v%c",&w,&r)
    if n!=2 || err!=nil || w!="ab1" || r!='中' { return false }
    n,err=fmt.Fscanln(strings.NewReader("-7 2.5\n"),&x,&f)
    if n!=2 || err!=nil || x != -7 || f!=2.5 { return false }
    n,err=fmt.Sscan("16 128",&x,&x)
    if n!=1 || err==nil || x!=16 { return false }
    n,err=fmt.Sscanln("17 18",&x)
    return n==1 && err!=nil && x==17
}
func Stdin() bool {
    var a,b int
    var s string
    if n,err:=fmt.Scan(&a); n!=0 || err!=io.EOF {return false}
    if os.WriteFile("/tmp/input",[]byte("42\nabc\n7 9\n"),0600)!=nil {return false}
    f,err:=os.Open("/tmp/input")
    if err!=nil { return false }
    os.Stdin=f
    if n,err:=fmt.Scanln(&a); n!=1 || err!=nil || a!=42 {return false}
    if n,err:=fmt.Scanf("%s\n",&s); n!=1 || err!=nil || s!="abc" {return false}
    n,err:=fmt.Scan(&a,&b)
    return n==2 && err==nil && a==7 && b==9
}`)
	for _, name := range []string{"Format", "Scan", "Stdin"} {
		gcCheck(t, m, name, 1)
	}
}

func TestDecimalFloatParsing(t *testing.T) {
	m := gcModule(t, `package probe
import ("strconv"; "math")
func Parse()bool{
    for _, bits:=range []int{32,64}{
        for s,want:=range map[string]float64{"000005":5,"9999999":9999999,"1.5e2":150,"0x1p1":2}{
            if got,err:=strconv.ParseFloat(s,bits); err!=nil || got!=want{return false}
        }
        for _,s:=range []string{"","2a"," 5","5/"}{
            if _,err:=strconv.ParseFloat(s,bits);err==nil{return false}
        }
        if n,err:=strconv.ParseFloat("-0",bits);err!=nil || !math.Signbit(n){return false}
    }
    return true
}`)
	gcCheck(t, m, "Parse", 1)
}

func TestContextAndLog(t *testing.T) {
	const source = `package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

func Fatal() {
	defer fmt.Println("returned")
	log.SetFlags(0)
	log.Fatalf("fatal %d", 7)
}

func main() {
	type key struct{}
	ctx, cancel := context.WithCancelCause(context.WithValue(context.Background(), key{}, 42))
	child, stop := context.WithCancel(ctx)
	defer stop()
	detached := context.WithoutCancel(child)
	done := make(chan error, 1)
	unhook := context.AfterFunc(child, func() { done <- context.Cause(child) })
	never := context.AfterFunc(child, func() { panic("stopped callback") })
	if !never() || never() {
		panic("stop must run once")
	}
	cause := errors.New("aborted")
	cancel(cause)
	<-child.Done()
	fmt.Println(child.Err() == context.Canceled, context.Cause(child) == cause, <-done, unhook())
	fmt.Println(detached.Done() == nil, detached.Err(), context.Cause(detached), detached.Value(key{}))
	timed, release := context.WithTimeoutCause(context.TODO(), time.Second, errors.New("late"))
	defer release()
	deadline, ok := timed.Deadline()
	fmt.Println(ok, time.Until(deadline))
	<-timed.Done()
	fmt.Println(timed.Err(), context.Cause(timed))

	var out bytes.Buffer
	logger := log.New(&out, "test: ", log.Lshortfile|log.Lmsgprefix)
	wrapper := func() { logger.Output(2, "source") }
//line library.go:123
	wrapper()
	log.SetOutput(&out)
	log.SetPrefix("default: ")
	log.SetFlags(0)
	log.Printf("%s=%d", "number", 42)
	defer func() { fmt.Print(out.String()); fmt.Println("recovered", recover()) }()
	log.Panicln("stop")
}`
	const want = "true true aborted false\ntrue <nil> <nil> 42\ntrue 1s\ncontext deadline exceeded late\n" +
		"library.go:123: test: source\ndefault: number=42\ndefault: stop\nrecovered stop\n\n"
	var out bytes.Buffer
	e := go2wasm.New()
	e.Output = &out
	wasm, err := e.Compile("main.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(t.Context(), wasm, "main"); err != nil || out.String() != want {
		t.Fatalf("context/log: %v, got %q, want %q", err, out.String(), want)
	}
	out.Reset()
	_, err = e.Call(t.Context(), wasm, "Fatal")
	status, ok := err.(interface{ ExitCode() int })
	if !ok || status.ExitCode() != 1 || out.String() != "fatal 7\n" {
		t.Fatalf("log.Fatal: %v, output %q", err, out.String())
	}
}

func TestFlagAndRand(t *testing.T) {
	const source = `package main

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
)

func main() {
	f := flag.NewFlagSet("test", flag.ContinueOnError)
	seed := f.Int64("seed", 0, "random seed")
	if err := f.Parse([]string{"-seed=42", "tail"}); err != nil {
		panic(err)
	}
	r := rand.New(rand.NewSource(*seed))
	fmt.Println(f.Arg(0), r.Int63(), r.Uint32(), r.Float64())
	os.Setenv("GODEBUG", "randseednop=0")
	rand.Seed(*seed)
	fmt.Println(rand.Uint64() == rand.New(rand.NewSource(*seed)).Uint64())
}`
	const want = "tail 3440579354231278675 283469975 0.604093851558642\ntrue\n"
	var out bytes.Buffer
	e := go2wasm.New()
	e.Output = &out
	wasm, err := e.Compile("main.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(t.Context(), wasm, "main"); err != nil || out.String() != want {
		t.Fatalf("flag/rand: %v, got %q, want %q", err, out.String(), want)
	}
}

func TestPortableCodecs(t *testing.T) {
	m := gcModule(t, `package main
import("encoding/json"; "encoding/xml"; "reflect")
type Item[T any] struct { Title string; Contents []T }
func Raw() bool {
    var x struct{ Body json.RawMessage }
    if json.Unmarshal([]byte("{\"Body\":[1,2]}"),&x)!=nil { return false }
    b,err:=json.Marshal(x)
    return err==nil && string(x.Body)=="[1,2]" && string(b)=="{\"Body\":[1,2]}"
}
func RoundTrip() bool {
    item:=Item[int]{"one & two",[]int{-1,2,5}}
    b,err:=json.Marshal(item)
    if err!=nil {return false}
    var x Item[int]
    if json.Unmarshal(b,&x)!=nil || !reflect.DeepEqual(x,item) {return false}
    b,err=xml.Marshal(x)
    var y Item[int]
    return err==nil && xml.Unmarshal(b,&y)==nil && reflect.DeepEqual(item,y)
}
func Bounds() bool {
    var b []byte
    v:=reflect.ValueOf(&b).Elem()
    v.SetBytes([]byte{1,2,3})
    v.SetLen(1)
    v.Grow(32)
    if len(b)!=1 || cap(b)<33 || b[:3][2]!=3 {return false}
    n,ok:=reflect.TypeAssert[int8](reflect.ValueOf(int8(-33)))
    return ok && n==-33 && reflect.TypeOf(n).OverflowInt(128) &&
         !reflect.TypeOf(n).OverflowInt(-128) && reflect.TypeOf(uint16(0)).OverflowUint(1<<16) &&
         reflect.TypeOf(float32(0)).OverflowFloat(1e100)
}
func main(){}`)
	gcCheck(t, m, "RoundTrip", 1)
	gcCheck(t, m, "Raw", 1)
	gcCheck(t, m, "Bounds", 1)
}

func TestPortableProcessAndProfile(t *testing.T) {
	m := gcModule(t, `package main
import("bytes";"context";"errors";"os";"os/exec";"runtime";"runtime/pprof";"strings")
func Commands() bool {
    if err:=exec.Command("missing").Run(); !errors.Is(err,exec.ErrNotFound){return false}
    if os.WriteFile("/tmp/tool",[]byte("data"),0755)!=nil || os.Setenv("PATH","/tmp")!=nil {return false}
    cmd:=exec.Command("tool","argument")
    if cmd.Path!="/tmp/tool" || !errors.Is(cmd.Run(),errors.ErrUnsupported){return false}
    ctx,cancel:=context.WithCancel(context.Background())
    cancel()
    return errors.Is(exec.CommandContext(ctx,"tool").Run(),context.Canceled)
}
func Truncated() bool {
    var buf [2048]byte
    var trace string
    for size:=len(buf);size>=0;size-- {
        if size<len(buf) {buf[size]=0xff}
        n:=runtime.Stack(buf[:size],false)
        if size==len(buf) {
            trace=string(buf[:n])
            if n==size || !strings.HasPrefix(trace,"goroutine 1 [running]:\n") ||
               !strings.Contains(trace,"main.Truncated()\n\t") || !strings.HasSuffix(trace," +0x0\n") {return false}
            size=n
        } else if n!=size || buf[n]!=0xff || string(buf[:n])!=trace[:n] {return false}
    }
    return true
}
func Stack() bool {
    p:=pprof.Lookup("goroutine")
    var b bytes.Buffer
    if p==nil || p.Count()!=1 || p.WriteTo(&b,2)!=nil {return false}
    return strings.Contains(b.String(),"main.Stack") && errors.Is(p.WriteTo(&b,0),errors.ErrUnsupported)
}
func main(){}`)
	gcCheck(t, m, "Commands", 1)
	gcCheck(t, m, "Stack", 1)
	gcCheck(t, m, "Truncated", 1)
}

func TestPrintWideConstants(t *testing.T) {
	e := go2wasm.New()
	var out bytes.Buffer
	e.Output = &out
	m, err := e.Compile("print.go", []byte(`package main
func main(){const wide=1<<32-1; println(wide,-1<<63,1<<64-1)}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(m); err != nil || out.String() != "4294967295 -9223372036854775808 18446744073709551615\n" {
		t.Fatalf("got %q, %v", out.String(), err)
	}
	for _, src := range []string{
		"var tooWide int = 1<<32; func main(){}",
		"func println(i int){}; func main(){println(1<<32)}",
		"func main(){print(1<<64)}",
	} {
		if _, err := e.Compile("bad.go", []byte("package main; "+src)); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}

func TestPortableFastPaths(t *testing.T) {
	m := gcModule(t, `package probe
import ("time"; "strings"; "strconv"; "fmt"; "math")
type named int
func (n named) String() string {return "named"}
func Format()bool{
    if fmt.Sprint(named(3))!="named"||fmt.Sprint(int64(-9223372036854775808))!="-9223372036854775808" ||fmt.Sprint(uint64(18446744073709551615))!="18446744073709551615" {return false}
    n,err:=strconv.ParseUint("9999999999999999999",10,64)
    if err!=nil||n!=9999999999999999999{return false}
    _,err=strconv.ParseUint("18446744073709551616",10,64)
    if err==nil{return false}
    _,err=strconv.ParseUint("12345x",10,64)
    return err!=nil
}
func Trimming()bool{
    seq:=""
    trim:=func(r rune)bool{ seq+=string(r);return r==' '||r=='界' }
    if strings.TrimFunc(" 界a界 ",trim)!="a" || seq!=" 界a 界a" {return false}
    seq=""
    if strings.TrimFunc("a",trim)!="a"||seq!="aa"{return false}
    return strings.TrimFunc("",nil)==""
}
func Clock()bool{
    const max time.Duration=1<<63-1
    now:=time.Now()
    for _,d:=range []time.Duration{0,1,-1,max,-max,-max-1}{
        then:=now.Add(d)
        if time.Since(then)!=now.Sub(then) || then.Before(now)!=(d<0) {return false}
    }
    return math.Float64bits(math.Abs(math.Float64frombits(1<<63)))==0
}`)
	for _, name := range []string{"Format", "Trimming", "Clock"} {
		gcCheck(t, m, name, 1)
	}
}
