package wirecheck

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Endpoint is an HTTP route found in the code, with the JSON it reads and
// writes.
//
// Routes are found from registration calls whose first argument is a
// constant path, such as e.GET("/users/:id", h) (echo, gin, chi, fiber)
// or http.HandleFunc("GET /users/{id}", h). Inside each handler, responses
// are found from c.JSON(status, v)-style calls, json.Encoder.Encode and
// helper functions that pass a parameter to one of those; requests from
// Bind-style calls and json.Decoder.Decode.
type Endpoint struct {
	// Route is the method and path, such as "GET /users/:id".
	// The method is "ANY" when the route accepts every method.
	Route string `json:"route"`
	// Pkg is the import path of the package registering the route.
	Pkg string `json:"pkg"`
	// Pos is the file:line of the route registration.
	Pos string `json:"pos"`
	// Request is the JSON body the handler decodes, if any.
	Request *Type `json:"request,omitempty"`
	// Responses maps status codes ("200", or "?" when not constant) to the
	// JSON body written with that status.
	Responses map[string]*Type `json:"responses,omitempty"`
}

var routeMethods = map[string]string{
	"GET": "GET", "POST": "POST", "PUT": "PUT", "PATCH": "PATCH", "DELETE": "DELETE",
	"HEAD": "HEAD", "OPTIONS": "OPTIONS", "Any": "ANY",
	"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE",
	"Head": "HEAD", "Options": "OPTIONS", "All": "ANY",
	"HandleFunc": "", "Handle": "",
}

// responseMethods write their second argument as JSON with the status in
// their first: c.JSON(status, v) in echo and gin, and friends.
var responseMethods = map[string]bool{
	"JSON": true, "IndentedJSON": true, "JSONPretty": true, "PureJSON": true,
	"AsciiJSON": true, "SecureJSON": true,
}

// bindMethods decode the request body into their only argument.
var bindMethods = map[string]bool{
	"Bind": true, "BindJSON": true, "ShouldBind": true, "ShouldBindJSON": true,
	"BodyParser": true,
}

type funcRef struct {
	decl *ast.FuncDecl
	info *types.Info
}

type ioKind int

const (
	ioNone ioKind = iota
	ioResponse
	ioRequest
)

// responder describes a helper function that writes a response or reads a
// request on behalf of its caller, such as writeJSON(w, status, v).
type responder struct {
	kind        ioKind
	valueParam  int    // index of the parameter holding the value, or -1
	fixed       *Type  // shape when the value is not a parameter
	statusParam int    // index of the status parameter, or -1
	status      string // status when it is not a parameter
}

type endpointFinder struct {
	x          *extractor
	fset       *token.FileSet
	dir        string
	funcs      map[string]funcRef
	responders map[string]responder
	endpoints  map[string]*Endpoint
}

func (x *extractor) findEndpoints(pkgs []*packages.Package, fset *token.FileSet, dir string) map[string]*Endpoint {
	f := &endpointFinder{
		x:          x,
		fset:       fset,
		dir:        dir,
		funcs:      map[string]funcRef{},
		responders: map[string]responder{},
		endpoints:  map[string]*Endpoint{},
	}
	for _, p := range pkgs {
		for _, file := range p.Syntax {
			for _, d := range file.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				if fn, ok := p.TypesInfo.Defs[fd.Name].(*types.Func); ok {
					f.funcs[fn.FullName()] = funcRef{decl: fd, info: p.TypesInfo}
				}
			}
		}
	}
	for name, ref := range f.funcs {
		if r, ok := f.responderOf(ref); ok {
			f.responders[name] = r
		}
	}
	for _, p := range pkgs {
		for _, file := range p.Syntax {
			ast.Inspect(file, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					f.route(p, call)
				}
				return true
			})
		}
	}
	if len(f.endpoints) == 0 {
		return nil
	}
	return f.endpoints
}

// route records call if it registers an HTTP route.
func (f *endpointFinder) route(p *packages.Package, call *ast.CallExpr) {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || len(call.Args) < 2 {
		return
	}
	method, ok := routeMethods[sel.Sel.Name]
	if !ok {
		return
	}
	path, ok := constString(call.Args[0], p.TypesInfo)
	if !ok {
		return
	}
	if method == "" { // net/http style pattern: "GET /x" or "/x"
		method = "ANY"
		if m, rest, ok := strings.Cut(path, " "); ok && m == strings.ToUpper(m) {
			method, path = m, strings.TrimSpace(rest)
		}
	}
	if !strings.HasPrefix(path, "/") {
		return
	}

	key := method + " " + path
	ep := f.endpoints[key]
	if ep == nil {
		ep = &Endpoint{Route: key, Pkg: p.PkgPath, Pos: f.pos(call.Pos())}
		f.endpoints[key] = ep
	}
	for _, arg := range call.Args[1:] {
		if body, info := f.handlerBody(arg, p.TypesInfo); body != nil {
			f.analyze(ep, body, info)
		}
	}
}

func (f *endpointFinder) pos(p token.Pos) string {
	position := f.fset.Position(p)
	name := position.Filename
	if abs, err := filepath.Abs(f.dir); err == nil {
		if rel, err := filepath.Rel(abs, name); err == nil && !strings.HasPrefix(rel, "..") {
			name = rel
		}
	}
	return filepath.ToSlash(name) + ":" + strconv.Itoa(position.Line)
}

// handlerBody returns the body of the function e refers to, if it is a
// function literal or a function declared in the loaded packages.
func (f *endpointFinder) handlerBody(e ast.Expr, info *types.Info) (*ast.BlockStmt, *types.Info) {
	switch h := ast.Unparen(e).(type) {
	case *ast.FuncLit:
		return h.Body, info
	case *ast.CallExpr: // conversion such as http.HandlerFunc(fn)
		if tv, ok := info.Types[h.Fun]; ok && tv.IsType() && len(h.Args) == 1 {
			return f.handlerBody(h.Args[0], info)
		}
	case *ast.Ident, *ast.SelectorExpr:
		if fn := funcObj(h, info); fn != nil {
			if ref, ok := f.funcs[fn.FullName()]; ok {
				return ref.decl.Body, ref.info
			}
		}
	}
	return nil, nil
}

func funcObj(e ast.Expr, info *types.Info) *types.Func {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		fn, _ := info.Uses[e].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		fn, _ := info.Uses[e.Sel].(*types.Func)
		return fn
	case *ast.IndexExpr: // generic instantiation
		return funcObj(e.X, info)
	}
	return nil
}

// analyze records the requests and responses in a handler body.
func (f *endpointFinder) analyze(ep *Endpoint, body *ast.BlockStmt, info *types.Info) {
	var lastStatus ast.Expr
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if kind, status, value := f.classify(call, info, &lastStatus); kind != ioNone {
			shape := f.valueShape(value, info, body)
			f.record(ep, kind, statusCode(status, info), shape)
			return true
		}
		fn := funcObj(call.Fun, info)
		if fn == nil {
			return true
		}
		r, ok := f.responders[fn.FullName()]
		if !ok {
			return true
		}
		shape := r.fixed
		if r.valueParam >= 0 && r.valueParam < len(call.Args) {
			shape = f.valueShape(call.Args[r.valueParam], info, body)
		}
		status := r.status
		if r.statusParam >= 0 && r.statusParam < len(call.Args) {
			status = statusCode(call.Args[r.statusParam], info)
		}
		if shape != nil {
			f.record(ep, r.kind, status, shape)
		}
		return true
	})
}

func (f *endpointFinder) record(ep *Endpoint, kind ioKind, status string, shape *Type) {
	if kind == ioRequest {
		ep.Request = mergeShape(ep.Request, shape)
		return
	}
	if ep.Responses == nil {
		ep.Responses = map[string]*Type{}
	}
	ep.Responses[status] = mergeShape(ep.Responses[status], shape)
}

// mergeShape combines two bodies written with the same status: objects
// get the union of their fields, anything else keeps the first.
func mergeShape(a, b *Type) *Type {
	if a == nil {
		return b
	}
	if a.Kind != KindObject || b.Kind != KindObject || a.Ref != "" || b.Ref != "" {
		return a
	}
	c := *a
	c.Fields = append([]Field(nil), a.Fields...)
	have := map[string]bool{}
	for _, fl := range a.Fields {
		have[fl.Name] = true
	}
	for _, fl := range b.Fields {
		if !have[fl.Name] {
			c.Fields = append(c.Fields, fl)
		}
	}
	return &c
}

// classify reports whether call writes a JSON response or reads a JSON
// request, returning the status expression (nil when implicit) and the
// value expression. lastStatus tracks w.WriteHeader calls.
func (f *endpointFinder) classify(call *ast.CallExpr, info *types.Info, lastStatus *ast.Expr) (ioKind, ast.Expr, ast.Expr) {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return ioNone, nil, nil
	}
	name, args := sel.Sel.Name, call.Args
	switch {
	case responseMethods[name] && len(args) >= 2:
		return ioResponse, args[0], args[1]
	case name == "JSON" && len(args) == 1: // fiber: c.Status(201).JSON(v)
		if inner, ok := ast.Unparen(sel.X).(*ast.CallExpr); ok {
			if s, ok := ast.Unparen(inner.Fun).(*ast.SelectorExpr); ok && s.Sel.Name == "Status" && len(inner.Args) == 1 {
				return ioResponse, inner.Args[0], args[0]
			}
		}
		return ioResponse, nil, args[0]
	case name == "Encode" && len(args) == 1 && isJSONType(info.TypeOf(sel.X), "Encoder"):
		return ioResponse, *lastStatus, args[0]
	case name == "Decode" && len(args) == 1 && isJSONType(info.TypeOf(sel.X), "Decoder"):
		return ioRequest, nil, args[0]
	case bindMethods[name] && len(args) == 1:
		return ioRequest, nil, args[0]
	case name == "WriteHeader" && len(args) == 1:
		*lastStatus = args[0]
	}
	return ioNone, nil, nil
}

func isJSONType(t types.Type, name string) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "encoding/json" && n.Obj().Name() == name
}

// statusCode returns the constant value of e, "200" when e is nil (the
// net/http default), or "?" when it is not constant.
func statusCode(e ast.Expr, info *types.Info) string {
	if e == nil {
		return "200"
	}
	if tv, ok := info.Types[e]; ok && tv.Value != nil {
		return tv.Value.ExactString()
	}
	return "?"
}

func constString(e ast.Expr, info *types.Info) (string, bool) {
	tv, ok := info.Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

// responderOf reports whether a function writes a response or reads a
// request on behalf of its caller.
func (f *endpointFinder) responderOf(ref funcRef) (responder, bool) {
	fn, _ := ref.info.Defs[ref.decl.Name].(*types.Func)
	if fn == nil {
		return responder{}, false
	}
	params := fn.Type().(*types.Signature).Params()
	paramIndex := func(e ast.Expr) int {
		if e == nil {
			return -1
		}
		e = ast.Unparen(e)
		if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
			e = ast.Unparen(u.X)
		}
		id, ok := e.(*ast.Ident)
		if !ok {
			return -1
		}
		obj := ref.info.Uses[id]
		for i := 0; i < params.Len(); i++ {
			if params.At(i) == obj {
				return i
			}
		}
		return -1
	}

	var r responder
	found := false
	var lastStatus ast.Expr
	ast.Inspect(ref.decl.Body, func(n ast.Node) bool {
		if found {
			return false
		}
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		kind, status, value := f.classify(call, ref.info, &lastStatus)
		if kind == ioNone {
			return true
		}
		r = responder{kind: kind, valueParam: paramIndex(value), statusParam: paramIndex(status)}
		if r.valueParam < 0 {
			r.fixed = f.valueShape(value, ref.info, ref.decl.Body)
		}
		if r.statusParam < 0 {
			r.status = statusCode(status, ref.info)
		}
		found = true
		return false
	})
	return r, found
}

// valueShape returns the JSON shape of the value e evaluates to. Unlike
// typeOf, it sees the keys of map literals, including map literals bound to
// a local variable or returned by a function in the loaded packages.
func (f *endpointFinder) valueShape(e ast.Expr, info *types.Info, scope *ast.BlockStmt) *Type {
	e = ast.Unparen(e)
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = ast.Unparen(u.X)
	}
	switch v := e.(type) {
	case *ast.CompositeLit:
		if t := f.mapLiteral(v, info, scope); t != nil {
			return t
		}
	case *ast.Ident:
		if lit := localInit(v, info, scope); lit != nil {
			if t := f.mapLiteral(lit, info, scope); t != nil {
				return t
			}
		}
	case *ast.CallExpr:
		if fn := funcObj(v.Fun, info); fn != nil {
			if ref, ok := f.funcs[fn.FullName()]; ok {
				if lit := returnedLiteral(ref.decl); lit != nil {
					if t := f.mapLiteral(lit, ref.info, ref.decl.Body); t != nil {
						return t
					}
				}
			}
		}
	}
	t := info.TypeOf(e)
	if t == nil {
		return &Type{Kind: KindAny}
	}
	return f.x.typeOf(t)
}

// mapLiteral returns the object shape of a map literal with constant
// string keys, or nil.
func (f *endpointFinder) mapLiteral(lit *ast.CompositeLit, info *types.Info, scope *ast.BlockStmt) *Type {
	t := info.TypeOf(lit)
	if t == nil {
		return nil
	}
	m, ok := t.Underlying().(*types.Map)
	if !ok {
		return nil
	}
	if b, ok := m.Key().Underlying().(*types.Basic); !ok || b.Info()&types.IsString == 0 {
		return nil
	}
	obj := &Type{Kind: KindObject}
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return nil
		}
		key, ok := constString(kv.Key, info)
		if !ok {
			return nil
		}
		obj.Fields = append(obj.Fields, Field{Name: key, Type: f.valueShape(kv.Value, info, scope)})
	}
	return obj
}

// localInit returns the composite literal a local variable was declared
// with (v := map[...]...{...} or var v = ...), if it is in scope.
func localInit(id *ast.Ident, info *types.Info, scope *ast.BlockStmt) *ast.CompositeLit {
	obj := info.Uses[id]
	if obj == nil || scope == nil {
		return nil
	}
	var lit *ast.CompositeLit
	ast.Inspect(scope, func(n ast.Node) bool {
		if lit != nil {
			return false
		}
		switch s := n.(type) {
		case *ast.AssignStmt:
			for i, l := range s.Lhs {
				if lid, ok := l.(*ast.Ident); ok && info.Defs[lid] == obj && i < len(s.Rhs) {
					lit, _ = ast.Unparen(s.Rhs[i]).(*ast.CompositeLit)
				}
			}
		case *ast.ValueSpec:
			for i, name := range s.Names {
				if info.Defs[name] == obj && i < len(s.Values) {
					lit, _ = ast.Unparen(s.Values[i]).(*ast.CompositeLit)
				}
			}
		}
		return true
	})
	return lit
}

// returnedLiteral returns the first composite literal the function returns
// as its first result, skipping returns such as "return nil, err".
func returnedLiteral(fd *ast.FuncDecl) *ast.CompositeLit {
	var lit *ast.CompositeLit
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if lit != nil {
			return false
		}
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		if ret, ok := n.(*ast.ReturnStmt); ok {
			if len(ret.Results) > 0 {
				lit, _ = ast.Unparen(ret.Results[0]).(*ast.CompositeLit)
			}
			return false
		}
		return true
	})
	return lit
}
