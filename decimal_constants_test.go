package go2wasm

import "testing"

func TestPortableDecimalLiterals(t *testing.T) {
	const source = `package probe
import ("go/constant"; "go/token")
func check(text string, n,d int64) bool {
	v := constant.MakeFromLiteral(text, token.FLOAT, 0)
	if v.Kind() != constant.Float { return false }
	num:=constant.MakeInt64(n)
	den:=constant.MakeInt64(d)
	return constant.Compare(v,token.EQL,constant.BinaryOp(num,token.QUO,den))
}
func Check() bool {
	return check("12.50",25,2) && check("0.1",1,10) && check(".000000000000000001",1,1000000000000000000) &&
	check("999999999999999999.",999999999999999999,1) && check("00.00",0,1) && check("00.09",9,100) &&
	check("1.25e-1",1,8) && check("0x1.8p-1",3,4) && check("1_0.5",21,2) &&
	check("0.0000000000000000010",1,1000000000000000000) &&
	constant.MakeFromLiteral(".",token.FLOAT,0).Kind()==constant.Unknown &&
	constant.MakeFromLiteral("1.2.3",token.FLOAT,0).Kind()==constant.Unknown
}`
	e := New()
	module, err := e.Compile("decimal.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Call(t.Context(), module, "Check")
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("decimal literals=%v,%v", got, err)
	}
}

func TestPortableSmallFractions(t *testing.T) {
	const src = `package probe
import "math/big"
func Check() bool {
	var r big.Rat
	for _,row:=range [][3]int64{{1,10,0},{15,25,0},{21,28,1},{-1,8,1},{1,-10,0},{0,7,1},{9007199254740991,1024,1},{1,9007199254740991,0}} {
		n,d:=row[0],row[1]
		x,exact:=r.SetFrac64(n,d).Float64()
		if x!=float64(n)/float64(d)||exact!=(row[2]==1) {return false}
	}
	r.SetFrac64(3,4)
	r.Denom().SetInt64(6)
	n,ok:=r.Float64()
	if n!=0.5 || !ok {return false}
	n,ok=r.SetFrac64(9007199254740993,1).Float64()
	return n==9007199254740992 && !ok && r.SetFrac64(150,200).RatString()=="3/4"
}`
	e := New()
	module, err := e.Compile("ratio.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Call(t.Context(), module, "Check")
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("fractions=%v,%v", got, err)
	}
}

func TestPortableFloatRatRoundTrip(t *testing.T) {
	const src = `package probe
import ("math/big";"math")
func Check() bool {
 var v big.Rat
 for _,x:=range []float64{0,-0.75,1.5,0.1,-0.1,0x1p-63,0x1p-64,0x1p63,0x1p64,math.SmallestNonzeroFloat64, math.MaxFloat64, math.Copysign(0,-1)} {
    if v.SetFloat64(x)==nil {return false}
    f,ok:=v.Float64()
    if !ok||f!=x{return false}
    if x==0 && v.RatString()!="0" {return false}
 }
 return v.SetFloat64(-0.75).RatString()=="-3/4" && v.SetFloat64(math.Inf(1))==nil && v.SetFloat64(math.NaN())==nil
}`
	e := New()
	module, err := e.Compile("fraction.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Call(t.Context(), module, "Check")
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("round trip=%v,%v", got, err)
	}
}
