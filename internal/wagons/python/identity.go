package python

// root is a root name of the SDK's spellings: the bare marker wagon, the
// package caravan_rpc, or a name bound by import caravan_rpc as Q anywhere in
// the file. Identity is decided in the module scope; a name imported as the
// SDK only inside a function is not established there.
type root struct {
	name   string
	marker bool // the bare marker; else a package, spelled name.wagon
	// ok is whether the root's identity is established in the file: it is
	// bound from the SDK in the module scope and bound by nothing else.
	ok bool
	// sdk is whether the module scope binds it from the SDK at all.
	sdk bool
	// prevent is the offset of the first binding that prevents identity,
	// and use that of the first use of the spelling, the @ for a decorator;
	// -1 when none.
	prevent, use int
}

// roots are the root names of a file. The name wagon can be both: the bare
// marker, and the package after import caravan_rpc as wagon.
type roots struct {
	marker   *root
	packages map[string]*root
}

// all returns every root.
func (rs roots) all() []*root {
	out := []*root{rs.marker}
	for _, r := range rs.packages {
		out = append(out, r)
	}
	return out
}

// accepts reports whether a module-scope binding of form f binds the root
// from the SDK.
func (r *root) accepts(f form) bool {
	switch {
	case r.marker:
		return f == sdkMarker
	case r.name == "caravan_rpc":
		return f == sdkPackage || f == sdkAlias
	}
	return f == sdkAlias
}

// identify decides the identity of every root name of the file.
//
// In the module scope, a root bound from the SDK and by nothing else is
// established. At any depth, a walrus or global of the root's name prevents
// it, and an assignment to or deletion of R.wagon, R being caravan_rpc or any
// name imported as caravan_rpc anywhere, prevents every root. A star import
// from another module may bind any name: it prevents every root.
func (a *analysis) identify() roots {
	rs := roots{marker: &root{name: "wagon", marker: true},
		packages: map[string]*root{"caravan_rpc": {name: "caravan_rpc"}}}
	every := -1
	for _, b := range a.bindings {
		switch {
		case b.form == sdkAlias && rs.packages[b.name] == nil:
			rs.packages[b.name] = &root{name: b.name}
		case b.form == starImport && b.scope == 0:
			every = earliest(every, a.stmtAt(b.stmt))
		}
	}
	for _, w := range a.writes {
		if w.attr == "wagon" && rs.packages[w.base] != nil {
			every = earliest(every, a.stmtAt(w.stmt))
		}
	}
	for _, r := range rs.all() {
		r.prevent, r.use = every, -1
		for _, bi := range a.byName[r.name] {
			b := a.bindings[bi]
			switch {
			case b.form == walrus || b.form == globalDecl:
				r.prevent = earliest(r.prevent, a.stmtAt(b.stmt))
			case b.scope != 0:
			case r.accepts(b.form):
				r.sdk = true
			default:
				r.prevent = earliest(r.prevent, a.stmtAt(b.stmt))
			}
		}
		r.ok = r.sdk && r.prevent < 0
	}
	for i, t := range a.toks {
		if t.kind != name || a.roles[i] != ref {
			continue
		}
		r, _ := a.spelled(rs, i)
		if r != nil && !r.ok && r.use < 0 && a.resolvesToModule(i) {
			r.use = t.start
			if s := a.stmtOf[i]; s >= 0 && a.stmts[s].kind == decorator && i == a.stmts[s].first+1 {
				r.use = a.stmtAt(s)
			}
		}
	}
	return rs
}

// spelled returns the root whose spelling starts at the name token i, and
// the token after the spelling: wagon, or a package root followed by .wagon,
// the root alone in parentheses or not. Where the file imports the package
// as wagon, wagon.wagon is the package's marker and any other wagon.x an
// attribute of the package, unless only the marker is bound from the SDK in
// the module scope.
func (a *analysis) spelled(rs roots, i int) (*root, int) {
	nm := a.ident(i)
	pkg := rs.packages[nm]
	bare := nm == rs.marker.name
	if pkg == nil && !bare {
		return nil, 0
	}
	_, e := a.grouped(i, i+1)
	dotted := a.isOp(e, ".")
	qualified := dotted && a.isIdent(e+1, "wagon")
	switch {
	case pkg != nil && qualified && (!bare || pkg.sdk || !rs.marker.sdk):
		return pkg, e + 2
	case !bare || (pkg != nil && dotted && !rs.marker.sdk):
		return nil, 0
	}
	return rs.marker, i + 1
}

// stmtAt returns the offset of a statement's first token.
func (a *analysis) stmtAt(si int) int { return a.toks[a.stmts[si].first].start }

// earliest returns the smaller of two offsets, -1 standing for none.
func earliest(x, y int) int {
	if x < 0 || (y >= 0 && y < x) {
		return y
	}
	return x
}
