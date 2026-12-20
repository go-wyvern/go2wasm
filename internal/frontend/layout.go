package frontend

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
)

// prepareLayouts preserves unsafe's non-evaluation rule. For variable-sized
// operands, go/types cannot fold the call and SSA would otherwise evaluate
// its argument, including calls, channel receives and nil dereferences.
// Carry the operand type on a typed nil pointer and the checked field path
// on integer constants until SSA instantiates the enclosing generic function.
func prepareLayouts(info *types.Info) {
	for expr, tv := range info.Types {
		call, ok := expr.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 || tv.Value != nil {
			continue
		}
		fun := ast.Unparen(call.Fun)
		var id *ast.Ident
		switch f := fun.(type) {
		case *ast.Ident:
			id = f
		case *ast.SelectorExpr:
			id = f.Sel
		default:
			continue
		}
		b, ok := info.Uses[id].(*types.Builtin)
		if !ok || b.Pkg() != types.Unsafe {
			continue
		}
		arg := ast.Unparen(call.Args[0])
		t := info.TypeOf(arg)
		var fields []int
		switch b.Name() {
		case "Sizeof", "Alignof":
		case "Offsetof":
			sel := info.Selections[arg.(*ast.SelectorExpr)]
			t, fields = sel.Recv(), sel.Index()
			if p, ok := t.Underlying().(*types.Pointer); ok {
				t = p.Elem()
			}
		default:
			continue
		}
		pos := arg.Pos()
		zero := &ast.Ident{NamePos: pos, Name: "nil"}
		ptr := types.NewPointer(t)
		info.Uses[zero] = types.Universe.Lookup("nil")
		info.Types[zero] = types.TypeAndValue{Type: ptr}
		call.Args = []ast.Expr{zero}
		params := []*types.Var{types.NewParam(pos, nil, "", ptr)}
		for _, i := range fields {
			k := &ast.BasicLit{ValuePos: pos, Kind: token.INT, Value: strconv.Itoa(i)}
			info.Types[k] = types.TypeAndValue{Type: types.Typ[types.Int], Value: constant.MakeInt64(int64(i))}
			call.Args = append(call.Args, k)
			params = append(params, types.NewParam(pos, nil, "", types.Typ[types.Int]))
		}
		sig := info.Types[fun]
		sig.Type = types.NewSignatureType(nil, nil, nil, types.NewTuple(params...), sig.Type.(*types.Signature).Results(), false)
		info.Types[fun], info.Types[call.Fun] = sig, sig
	}
}

// For an array range with at most one iteration variable and constant
// length, Go does not evaluate the operand. The SSA builder still visits
// it for effects. Give it the typed, nil pointer to an array of that length.
func prepareArrayRanges(files []*ast.File, info *types.Info) {
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			r, ok := n.(*ast.RangeStmt)
			if !ok {
				return true
			}
			if r.Value != nil {
				if id, ok := r.Value.(*ast.Ident); !ok || id.Name != "_" {
					return true
				}
			}
			t := info.TypeOf(r.X).Underlying()
			if ptr, ok := t.(*types.Pointer); ok {
				t = ptr.Elem().Underlying()
			}
			a, ok := t.(*types.Array)
			if !ok {
				return true
			}
			pure := true
			ast.Inspect(r.X, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.FuncLit:
					return false
				case *ast.CallExpr:
					if info.Types[x].Value != nil {
						return false
					}
					if !info.Types[x.Fun].IsType() {
						pure = false
					}
				case *ast.UnaryExpr:
					if x.Op == token.ARROW {
						pure = false
					}
				}
				return pure
			})
			if pure {
				zero := &ast.Ident{NamePos: r.X.Pos(), Name: "nil"}
				info.Uses[zero] = types.Universe.Lookup("nil")
				info.Types[zero] = types.TypeAndValue{Type: types.NewPointer(a)}
				r.X = zero
			}
			return true
		})
	}
}
