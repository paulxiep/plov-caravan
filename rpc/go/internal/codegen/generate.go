package codegen

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"strconv"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

// Options controls Go code generation for a single .interface.json file.
type Options struct {
	Package  string
	OrigBase string
	Caller   bool
}

// Generate produces formatted Go source bytes for d.
func Generate(d *description.Description, opts Options) ([]byte, error) {
	if !IsValidPackageName(opts.Package) {
		return nil, fmt.Errorf("invalid Go package name %q", opts.Package)
	}
	g := newGenerator(d, opts)
	raw := g.emit()
	formatted, err := format.Source(raw)
	if err != nil {
		return nil, fmt.Errorf("format generated Go for %s: %w\n--- raw ---\n%s", opts.OrigBase, err, string(raw))
	}
	return formatted, nil
}

// IsValidPackageName reports whether pkg is a valid non-blank Go package identifier.
func IsValidPackageName(pkg string) bool {
	if pkg == "" || pkg == "_" {
		return false
	}
	return token.IsIdentifier(pkg) && !token.Lookup(pkg).IsKeyword()
}

type generator struct {
	d    *description.Description
	opts Options

	usedTop map[string]bool

	descName      string
	clientIface   string
	providerIface string

	typeNames   map[string]string            // wire $defs name -> Go type name
	structField map[string]map[string]string // wire struct name -> wire field name -> Go field name
	enumConsts  map[string]map[string]string // wire enum name -> wire value -> Go const name
	errorNames  map[string]string            // wire error name -> Go error struct name

	methodNames map[string]string            // wire method name -> Go method name
	argsNames   map[string]string            // wire method name -> Go Args struct name
	paramsNames map[string]string            // wire method name -> Go Params struct name
	paramFields map[string]map[string]string // wire method name -> wire param name -> Go field name

	hasStructs bool
}

func newGenerator(d *description.Description, opts Options) *generator {
	g := &generator{
		d:           d,
		opts:        opts,
		usedTop:     make(map[string]bool),
		typeNames:   make(map[string]string, len(d.Types)),
		structField: make(map[string]map[string]string),
		enumConsts:  make(map[string]map[string]string),
		errorNames:  make(map[string]string, len(d.Errors)),
		methodNames: make(map[string]string, len(d.Methods)),
		argsNames:   make(map[string]string, len(d.Methods)),
		paramsNames: make(map[string]string, len(d.Methods)),
		paramFields: make(map[string]map[string]string, len(d.Methods)),
	}

	// Reserve Go predeclared universe names so generated types never shadow them.
	for _, pre := range []string{
		"any", "bool", "byte", "comparable", "complex64", "complex128",
		"error", "float32", "float64", "int", "int8", "int16", "int32", "int64",
		"rune", "string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"true", "false", "iota", "nil",
		"append", "cap", "clear", "close", "complex", "copy", "delete", "imag",
		"len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover",
		"context", "json", "errors", "fmt", "wire", "_caravan",
	} {
		g.usedTop[pre] = true
	}

	// 1. Client interface, Provider interface (provider mode), and Descriptor var.
	g.clientIface = g.claimTop(d.Name)
	if !opts.Caller {
		g.providerIface = g.claimTop(d.Name + "Provider")
		g.descName = g.claimTop(d.Name + "Wagon")
	} else {
		g.descName = g.claimTop(d.Name + "Caller")
	}

	// 2. Named types ($defs, already sorted by wire name).
	for _, nt := range d.Types {
		g.typeNames[nt.Name] = g.claimTop(nt.Name)
		if nt.Kind == description.Struct {
			g.hasStructs = true
			usedF := make(map[string]bool, len(nt.Fields))
			fm := make(map[string]string, len(nt.Fields))
			for _, f := range nt.Fields {
				fm[f.Name] = claimUnique(usedF, PascalCase(f.Name))
			}
			g.structField[nt.Name] = fm
		}
	}

	// 3. Declared errors (already sorted by wire name).
	for _, de := range d.Errors {
		g.errorNames[de.Name] = g.claimTop(de.Name)
	}

	// 4. Methods, Args structs, Params structs (already sorted by wire name).
	usedMethods := make(map[string]bool, len(d.Methods))
	for _, m := range d.Methods {
		mName := claimUnique(usedMethods, PascalCase(m.Name))
		g.methodNames[m.Name] = mName
		if len(m.Params) > 0 {
			g.argsNames[m.Name] = g.claimTop(mName + "Args")
			if !opts.Caller {
				g.paramsNames[m.Name] = g.claimTop(mName + "Input")
			}
			usedP := make(map[string]bool, len(m.Params))
			pm := make(map[string]string, len(m.Params))
			for _, p := range m.Params {
				pm[p.Name] = claimUnique(usedP, PascalCase(p.Name))
			}
			g.paramFields[m.Name] = pm
		}
	}

	// 5. Enum constants (sorted by enum name, then wire value).
	for _, nt := range d.Types {
		if nt.Kind != description.Enum {
			continue
		}
		goType := g.typeNames[nt.Name]
		cm := make(map[string]string, len(nt.Values))
		for _, v := range nt.Values {
			cand := goType + EnumSuffix(v)
			cm[v] = g.claimTop(cand)
		}
		g.enumConsts[nt.Name] = cm
	}

	return g
}

func (g *generator) claimTop(candidate string) string {
	return claimUnique(g.usedTop, candidate)
}

func claimUnique(used map[string]bool, candidate string) string {
	if candidate == "" || isGoKeyword(candidate) {
		candidate = "X" + candidate
	}
	if !used[candidate] {
		used[candidate] = true
		return candidate
	}
	for n := 2; ; n++ {
		alt := fmt.Sprintf("%s_%d", candidate, n)
		if !used[alt] {
			used[alt] = true
			return alt
		}
	}
}

func (g *generator) goType(t description.Type) string {
	if t.Nullable {
		base := t
		base.Nullable = false
		return "*" + g.goType(base)
	}
	switch t.Kind {
	case description.Boolean:
		return "bool"
	case description.Integer:
		return "int64"
	case description.Number:
		return "float64"
	case description.String:
		return "string"
	case description.Bytes:
		return "[]byte"
	case description.List:
		return "[]" + g.goType(*t.Elem)
	case description.Map:
		return "map[string]" + g.goType(*t.Elem)
	case description.Ref:
		return g.typeNames[t.Ref]
	default:
		return "any"
	}
}

func (g *generator) encodeExpr(t description.Type) string {
	if t.Nullable {
		base := t
		base.Nullable = false
		return fmt.Sprintf("_caravan.NullableEncoder(%s)", g.encodeExpr(base))
	}
	switch t.Kind {
	case description.Boolean:
		return "_caravan.EncodeBool"
	case description.Integer:
		return "_caravan.EncodeInt"
	case description.Number:
		return "_caravan.EncodeFloat"
	case description.String:
		return "_caravan.EncodeString"
	case description.Bytes:
		return "_caravan.EncodeBytes"
	case description.List:
		return fmt.Sprintf("_caravan.SliceEncoder(%s)", g.encodeExpr(*t.Elem))
	case description.Map:
		return fmt.Sprintf("_caravan.MapEncoder(%s)", g.encodeExpr(*t.Elem))
	case description.Ref:
		return g.helperPrefix() + "Encode_" + t.Ref
	default:
		return "nil"
	}
}

func (g *generator) decodeExpr(t description.Type) string {
	if t.Nullable {
		base := t
		base.Nullable = false
		return fmt.Sprintf("_caravan.NullableDecoder(%s)", g.decodeExpr(base))
	}
	switch t.Kind {
	case description.Boolean:
		return "_caravan.DecodeBool"
	case description.Integer:
		return "_caravan.DecodeInt"
	case description.Number:
		return "_caravan.DecodeFloat"
	case description.String:
		return "_caravan.DecodeString"
	case description.Bytes:
		return "_caravan.DecodeBytes"
	case description.List:
		return fmt.Sprintf("_caravan.SliceDecoder(%s)", g.decodeExpr(*t.Elem))
	case description.Map:
		return fmt.Sprintf("_caravan.MapDecoder(%s)", g.decodeExpr(*t.Elem))
	case description.Ref:
		return g.helperPrefix() + "Decode_" + t.Ref
	default:
		return "nil"
	}
}

func (g *generator) helperPrefix() string {
	return "_caravan_" + g.d.Name + "_"
}

func (g *generator) emit() []byte {
	var body bytes.Buffer

	// Marker statement (immediately after imports).
	markFn := "MarkWagon"
	if g.opts.Caller {
		markFn = "MarkCaller"
	}
	fmt.Fprintf(&body, "var _ = _caravan.%s(%q, %q, %q, %q, %q)\n\n",
		markFn, "go", g.opts.OrigBase, g.d.Name, g.d.Version.String(), g.d.Digest)

	// Named types ($defs).
	for _, nt := range g.d.Types {
		g.emitNamedType(&body, nt)
	}

	// Declared errors.
	for _, de := range g.d.Errors {
		g.emitDeclaredError(&body, de)
	}

	// Method Args (and provider Params) structs.
	for _, m := range g.d.Methods {
		if len(m.Params) == 0 {
			continue
		}
		g.emitArgsStruct(&body, m)
		if !g.opts.Caller {
			g.emitParamsStruct(&body, m)
		}
	}

	// Client interface.
	fmt.Fprintf(&body, "type %s interface {\n", g.clientIface)
	for _, m := range g.d.Methods {
		g.emitMethodSig(&body, m, false)
	}
	body.WriteString("}\n\n")

	// Provider interface (provider mode only).
	if !g.opts.Caller {
		fmt.Fprintf(&body, "type %s interface {\n", g.providerIface)
		for _, m := range g.d.Methods {
			g.emitMethodSig(&body, m, true)
		}
		body.WriteString("}\n\n")
	}

	// Descriptor var.
	if g.opts.Caller {
		fmt.Fprintf(&body, "var %s = _caravan.PinCaller(&_caravan.Caller[%s]{\n", g.descName, g.clientIface)
		fmt.Fprintf(&body, "\tName: %q,\n", g.d.Name)
		fmt.Fprintf(&body, "\tVersion: %q,\n", g.d.Version.String())
		fmt.Fprintf(&body, "\tDigest: %q,\n", g.d.Digest)
		fmt.Fprintf(&body, "\tNewClient: func(c *wire.Client) %s { return &%sclient{client: c} },\n", g.clientIface, g.helperPrefix())
		fmt.Fprintf(&body, "\tNewDynamicClient: func(d _caravan.Dispatcher) %s { return &%sclient{dispatch: d} },\n", g.clientIface, g.helperPrefix())
		body.WriteString("})\n\n")
	} else {
		fmt.Fprintf(&body, "var %s = _caravan.PinWagon(&_caravan.Wagon[%s, %s]{\n", g.descName, g.clientIface, g.providerIface)
		fmt.Fprintf(&body, "\tName: %q,\n", g.d.Name)
		fmt.Fprintf(&body, "\tVersion: %q,\n", g.d.Version.String())
		fmt.Fprintf(&body, "\tDigest: %q,\n", g.d.Digest)
		fmt.Fprintf(&body, "\tNewClient: func(c *wire.Client) %s { return &%sclient{client: c} },\n", g.clientIface, g.helperPrefix())
		fmt.Fprintf(&body, "\tNewDynamicClient: func(d _caravan.Dispatcher) %s { return &%sclient{dispatch: d} },\n", g.clientIface, g.helperPrefix())
		fmt.Fprintf(&body, "\tBuildSpec: %sbuildSpec,\n", g.helperPrefix())
		body.WriteString("})\n\n")
	}

	// Client implementation.
	fmt.Fprintf(&body, "type %sclient struct {\n\tclient *wire.Client\n\tdispatch _caravan.Dispatcher\n}\n\n", g.helperPrefix())
	for _, m := range g.d.Methods {
		g.emitClientMethod(&body, m)
	}

	// Server adapter (provider mode only).
	if !g.opts.Caller {
		g.emitBuildSpec(&body)
		if len(g.d.Errors) > 0 {
			g.emitEncodeDeclaredError(&body)
		}
	}

	// Named type codecs.
	for _, nt := range g.d.Types {
		g.emitNamedTypeCodec(&body, nt)
	}

	bodyBytes := body.Bytes()
	needsContext := len(g.d.Methods) > 0
	needsJSON := len(g.d.Types) > 0 || (!g.opts.Caller && len(g.d.Methods) > 0) || hasOptNullParam(g.d)
	needsErrors := !g.opts.Caller && len(g.d.Errors) > 0
	needsFmt := hasNonEmptyStruct(g.d)

	var b bytes.Buffer
	// Provenance lines 1-2.
	fmt.Fprintf(&b, "%s\n", ProvenanceLine1)
	fmt.Fprintf(&b, "%s\n\n", ProvenanceLine2(g.opts.OrigBase, g.opts.Caller))
	fmt.Fprintf(&b, "package %s\n\n", g.opts.Package)

	b.WriteString("import (\n")
	if needsContext {
		b.WriteString("\t\"context\"\n")
	}
	if needsJSON {
		b.WriteString("\t\"encoding/json\"\n")
	}
	if needsErrors {
		b.WriteString("\t\"errors\"\n")
	}
	if needsFmt {
		b.WriteString("\t\"fmt\"\n")
	}
	b.WriteString("\n\t\"github.com/paulxiep/caravan/conformance/wire\"\n")
	fmt.Fprintf(&b, "\t_caravan %q\n", GeneratedImportPath)
	b.WriteString(")\n\n")
	b.Write(bodyBytes)
	return b.Bytes()
}

func hasOptNullParam(d *description.Description) bool {
	for _, m := range d.Methods {
		for _, p := range m.Params {
			if p.Optional() && p.Schema.Nullable {
				return true
			}
		}
	}
	return false
}

func hasNonEmptyStruct(d *description.Description) bool {
	for _, nt := range d.Types {
		if nt.Kind == description.Struct && len(nt.Fields) > 0 {
			return true
		}
	}
	return false
}

func (g *generator) emitNamedType(b *bytes.Buffer, nt description.NamedType) {
	goName := g.typeNames[nt.Name]
	switch nt.Kind {
	case description.Enum:
		fmt.Fprintf(b, "type %s string\n\n", goName)
		if len(nt.Values) > 0 {
			b.WriteString("const (\n")
			for _, v := range nt.Values {
				fmt.Fprintf(b, "\t%s %s = %q\n", g.enumConsts[nt.Name][v], goName, v)
			}
			b.WriteString(")\n\n")
		}
	case description.Struct:
		fmt.Fprintf(b, "type %s struct {\n", goName)
		for _, f := range nt.Fields {
			fmt.Fprintf(b, "\t%s %s\n", g.structField[nt.Name][f.Name], g.goType(f.Type))
		}
		b.WriteString("}\n\n")
	}
}

func (g *generator) emitDeclaredError(b *bytes.Buffer, de description.DeclaredError) {
	goName := g.errorNames[de.Name]
	fmt.Fprintf(b, "type %s struct {\n", goName)
	b.WriteString("\tMessage string\n")
	if de.Details != nil {
		fmt.Fprintf(b, "\tDetails %s\n", g.goType(*de.Details))
	}
	b.WriteString("}\n\n")
	fmt.Fprintf(b, "func (e *%s) Error() string {\n", goName)
	fmt.Fprintf(b, "\tif e == nil {\n\t\treturn %q\n\t}\n", de.Name+": <nil>")
	fmt.Fprintf(b, "\tif e.Message != \"\" {\n\t\treturn %q + e.Message\n\t}\n", de.Name+": ")
	fmt.Fprintf(b, "\treturn %q\n}\n\n", de.Name)
}

func (g *generator) emitArgsStruct(b *bytes.Buffer, m description.Method) {
	fmt.Fprintf(b, "type %s struct {\n", g.argsNames[m.Name])
	for _, p := range m.Params {
		fieldName := g.paramFields[m.Name][p.Name]
		if !p.Optional() {
			fmt.Fprintf(b, "\t%s %s\n", fieldName, g.goType(p.Schema))
		} else if p.Schema.Nullable {
			base := p.Schema
			base.Nullable = false
			fmt.Fprintf(b, "\t%s _caravan.OptNull[%s]\n", fieldName, g.goType(base))
		} else {
			fmt.Fprintf(b, "\t%s _caravan.Opt[%s]\n", fieldName, g.goType(p.Schema))
		}
	}
	b.WriteString("}\n\n")
}

func (g *generator) emitParamsStruct(b *bytes.Buffer, m description.Method) {
	fmt.Fprintf(b, "type %s struct {\n", g.paramsNames[m.Name])
	for _, p := range m.Params {
		fieldName := g.paramFields[m.Name][p.Name]
		fmt.Fprintf(b, "\t%s %s\n", fieldName, g.goType(p.Schema))
	}
	b.WriteString("}\n\n")
}

func (g *generator) emitMethodSig(b *bytes.Buffer, m description.Method, provider bool) {
	mName := g.methodNames[m.Name]
	var paramSig string
	if len(m.Params) == 0 {
		paramSig = "ctx context.Context"
	} else if provider {
		paramSig = fmt.Sprintf("ctx context.Context, args %s", g.paramsNames[m.Name])
	} else {
		paramSig = fmt.Sprintf("ctx context.Context, args %s", g.argsNames[m.Name])
	}
	if m.Result == nil {
		fmt.Fprintf(b, "\t%s(%s) error\n", mName, paramSig)
	} else {
		fmt.Fprintf(b, "\t%s(%s) (%s, error)\n", mName, paramSig, g.goType(*m.Result))
	}
}

func (g *generator) emitClientMethod(b *bytes.Buffer, m description.Method) {
	mName := g.methodNames[m.Name]
	recv := fmt.Sprintf("(c *%sclient)", g.helperPrefix())
	var paramSig string
	if len(m.Params) == 0 {
		paramSig = "ctx context.Context"
	} else {
		paramSig = fmt.Sprintf("ctx context.Context, args %s", g.argsNames[m.Name])
	}
	if m.Result == nil {
		fmt.Fprintf(b, "func %s %s(%s) error {\n", recv, mName, paramSig)
	} else {
		fmt.Fprintf(b, "func %s %s(%s) (%s, error) {\n", recv, mName, paramSig, g.goType(*m.Result))
		fmt.Fprintf(b, "\tvar _zero %s\n", g.goType(*m.Result))
	}

	retPrefix := "return "
	if m.Result != nil {
		retPrefix = "return _zero, "
	}

	b.WriteString("\t_d := _caravan.Dispatch{Mode: _caravan.DispatchHTTP, WireClient: c.client}\n")
	b.WriteString("\tif c.dispatch != nil {\n")
	b.WriteString("\t\t_d = c.dispatch()\n")
	fmt.Fprintf(b, "\t\tif _d.Err != nil {\n\t\t\t%s_d.Err\n\t\t}\n", retPrefix)
	b.WriteString("\t\tswitch _d.Mode {\n")
	fmt.Fprintf(b, "\t\tcase _caravan.DispatchFunction:\n\t\t\t%s_caravan.FunctionUnsupportedError(%q, %q)\n", retPrefix, g.d.Name, m.Name)
	b.WriteString("\t\tcase _caravan.DispatchLocal:\n")
	if g.opts.Caller {
		fmt.Fprintf(b, "\t\t\t%s_caravan.NoProviderError(%q, %q)\n", retPrefix, g.d.Name, m.Name)
	} else {
		fmt.Fprintf(b, "\t\t\t_impl, _ok := _d.Provider.(%s)\n", g.providerIface)
		fmt.Fprintf(b, "\t\t\tif !_ok || _caravan.IsNilValue(_impl) {\n\t\t\t\t%s_caravan.NoProviderError(%q, %q)\n\t\t\t}\n", retPrefix, g.d.Name, m.Name)
		if len(m.Params) == 0 {
			fmt.Fprintf(b, "\t\t\treturn _impl.%s(ctx)\n", mName)
		} else {
			fmt.Fprintf(b, "\t\t\tvar _input %s\n", g.paramsNames[m.Name])
			for _, p := range m.Params {
				fieldName := g.paramFields[m.Name][p.Name]
				if !p.Optional() {
					fmt.Fprintf(b, "\t\t\t_input.%s = args.%s\n", fieldName, fieldName)
				} else if p.Schema.Nullable {
					fmt.Fprintf(b, "\t\t\tif args.%s.IsSet() {\n\t\t\t\tif !args.%s.IsNull() {\n\t\t\t\t\t_v := args.%s.Val()\n\t\t\t\t\t_input.%s = &_v\n\t\t\t\t}\n\t\t\t} else {\n\t\t\t\t_v, _err := _caravan.DecodeDefault(%s, %s)\n\t\t\t\tif _err != nil {\n\t\t\t\t\t%s_caravan.BadArgContractError(%q, _err)\n\t\t\t\t}\n\t\t\t\t_input.%s = _v\n\t\t\t}\n",
						fieldName, fieldName, fieldName, fieldName, strconv.Quote(string(p.Default)), g.decodeExpr(p.Schema), retPrefix, p.Name, fieldName)
				} else {
					fmt.Fprintf(b, "\t\t\tif _v, _ok := args.%s.Get(); _ok {\n\t\t\t\t_input.%s = _v\n\t\t\t} else {\n\t\t\t\t_v, _err := _caravan.DecodeDefault(%s, %s)\n\t\t\t\tif _err != nil {\n\t\t\t\t\t%s_caravan.BadArgContractError(%q, _err)\n\t\t\t\t}\n\t\t\t\t_input.%s = _v\n\t\t\t}\n",
						fieldName, fieldName, strconv.Quote(string(p.Default)), g.decodeExpr(p.Schema), retPrefix, p.Name, fieldName)
				}
			}
			fmt.Fprintf(b, "\t\t\treturn _impl.%s(ctx, _input)\n", mName)
		}
	}
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")

	b.WriteString("\t_wireArgs := map[string]any{}\n")
	for _, p := range m.Params {
		fieldName := g.paramFields[m.Name][p.Name]
		errRet := "return _caravan.BadArgContractError"
		if m.Result != nil {
			errRet = "return _zero, _caravan.BadArgContractError"
		}
		if !p.Optional() {
			fmt.Fprintf(b, "\t{\n\t\t_raw, _err := (%s)(args.%s, 2)\n\t\tif _err != nil {\n\t\t\t%s(%q, _err)\n\t\t}\n\t\t_wireArgs[%q] = _raw\n\t}\n",
				g.encodeExpr(p.Schema), fieldName, errRet, p.Name, p.Name)
		} else if p.Schema.Nullable {
			base := p.Schema
			base.Nullable = false
			fmt.Fprintf(b, "\tif args.%s.IsSet() {\n\t\tif args.%s.IsNull() {\n\t\t\t_wireArgs[%q] = json.RawMessage(\"null\")\n\t\t} else {\n\t\t\t_raw, _err := (%s)(args.%s.Val(), 2)\n\t\t\tif _err != nil {\n\t\t\t\t%s(%q, _err)\n\t\t\t}\n\t\t\t_wireArgs[%q] = _raw\n\t\t}\n\t}\n",
				fieldName, fieldName, p.Name, g.encodeExpr(base), fieldName, errRet, p.Name, p.Name)
		} else {
			fmt.Fprintf(b, "\tif _val, _ok := args.%s.Get(); _ok {\n\t\t_raw, _err := (%s)(_val, 2)\n\t\tif _err != nil {\n\t\t\t%s(%q, _err)\n\t\t}\n\t\t_wireArgs[%q] = _raw\n\t}\n",
				fieldName, g.encodeExpr(p.Schema), errRet, p.Name, p.Name)
		}
	}

	mapErrExpr := "nil"
	if len(m.Errors) > 0 {
		mapErrExpr = g.helperPrefix() + "mapErr_" + m.Name
	}
	if m.Result == nil {
		fmt.Fprintf(b, "\treturn _caravan.CallVoidWithTimeout(ctx, _d.WireClient, _d.Timeout, %q, %q, %q, _wireArgs, %s)\n}\n\n",
			g.d.Name, g.d.Identity(), m.Name, mapErrExpr)
	} else {
		fmt.Fprintf(b, "\treturn _caravan.CallWithTimeout(ctx, _d.WireClient, _d.Timeout, %q, %q, %q, _wireArgs, %s, %s)\n}\n\n",
			g.d.Name, g.d.Identity(), m.Name, g.decodeExpr(*m.Result), mapErrExpr)
	}

	if len(m.Errors) > 0 {
		fmt.Fprintf(b, "func %smapErr_%s(rem *wire.RemoteError) error {\n", g.helperPrefix(), m.Name)
		b.WriteString("\tswitch rem.Code {\n")
		for _, errCode := range m.Errors {
			de, ok := g.d.Error(errCode)
			if !ok {
				continue
			}
			goErrName := g.errorNames[de.Name]
			fmt.Fprintf(b, "\tcase %q:\n", de.Name)
			if de.Details == nil {
				fmt.Fprintf(b, "\t\tif len(rem.Details) == 0 || _caravan.IsNull(rem.Details) {\n\t\t\treturn &%s{Message: rem.Message}\n\t\t}\n", goErrName)
			} else {
				fmt.Fprintf(b, "\t\tif len(rem.Details) > 0 && !_caravan.IsNull(rem.Details) {\n\t\t\tif _d, _err := (%s)(rem.Details, 2); _err == nil {\n\t\t\t\treturn &%s{Message: rem.Message, Details: _d}\n\t\t\t}\n\t\t}\n",
					g.decodeExpr(*de.Details), goErrName)
			}
		}
		b.WriteString("\t}\n\treturn rem\n}\n\n")
	}
}

func (g *generator) emitBuildSpec(b *bytes.Buffer) {
	fmt.Fprintf(b, "func %sbuildSpec(impl %s) wire.InterfaceSpec {\n", g.helperPrefix(), g.providerIface)
	fmt.Fprintf(b, "\tmethods := map[string]wire.MethodFunc{\n")
	for _, m := range g.d.Methods {
		mName := g.methodNames[m.Name]
		fmt.Fprintf(b, "\t\t%q: func(ctx context.Context, rawArgs map[string]json.RawMessage) (any, *wire.ErrorBody, error) {\n", m.Name)
		// Reject unknown parameter names.
		if len(m.Params) == 0 {
			b.WriteString("\t\t\tif err := _caravan.CheckArgsKeys(rawArgs, nil); err != nil {\n\t\t\t\treturn nil, nil, err\n\t\t\t}\n")
		} else {
			fmt.Fprintf(b, "\t\t\tif err := _caravan.CheckArgsKeys(rawArgs, %sargKeys_%s); err != nil {\n\t\t\t\treturn nil, nil, err\n\t\t\t}\n", g.helperPrefix(), m.Name)
			fmt.Fprintf(b, "\t\t\tvar params %s\n", g.paramsNames[m.Name])
			for _, p := range m.Params {
				fieldName := g.paramFields[m.Name][p.Name]
				if !p.Optional() {
					fmt.Fprintf(b, "\t\t\t{\n\t\t\t\tv, err := _caravan.DecodeRequiredArg(rawArgs, %q, %s)\n\t\t\t\tif err != nil {\n\t\t\t\t\treturn nil, nil, err\n\t\t\t\t}\n\t\t\t\tparams.%s = v\n\t\t\t}\n",
						p.Name, g.decodeExpr(p.Schema), fieldName)
				} else {
					fmt.Fprintf(b, "\t\t\t{\n\t\t\t\tv, err := _caravan.DecodeOptionalArg(rawArgs, %q, %s, %s)\n\t\t\t\tif err != nil {\n\t\t\t\t\treturn nil, nil, err\n\t\t\t\t}\n\t\t\t\tparams.%s = v\n\t\t\t}\n",
						p.Name, strconv.Quote(string(p.Default)), g.decodeExpr(p.Schema), fieldName)
				}
			}
		}
		encDecl := "nil"
		if len(g.d.Errors) > 0 {
			encDecl = g.helperPrefix() + "encodeErr"
		}
		callArg := "ctx"
		if len(m.Params) > 0 {
			callArg = "ctx, params"
		}
		if m.Result == nil {
			fmt.Fprintf(b, "\t\t\tif err := impl.%s(%s); err != nil {\n\t\t\t\tbody, callErr := _caravan.MapProviderError(err, %s)\n\t\t\t\treturn nil, body, callErr\n\t\t\t}\n\t\t\treturn nil, nil, nil\n",
				mName, callArg, encDecl)
		} else {
			fmt.Fprintf(b, "\t\t\tres, err := impl.%s(%s)\n\t\t\tif err != nil {\n\t\t\t\tbody, callErr := _caravan.MapProviderError(err, %s)\n\t\t\t\treturn nil, body, callErr\n\t\t\t}\n",
				mName, callArg, encDecl)
			fmt.Fprintf(b, "\t\t\trawRes, encErr := (%s)(res, 1)\n\t\t\tif encErr != nil {\n\t\t\t\treturn nil, nil, encErr\n\t\t\t}\n\t\t\treturn rawRes, nil, nil\n",
				g.encodeExpr(*m.Result))
		}
		b.WriteString("\t\t},\n")
	}
	b.WriteString("\t}\n")
	fmt.Fprintf(b, "\treturn wire.InterfaceSpec{\n\t\tName: %q,\n\t\tVersion: %q,\n\t\tMethods: methods,\n\t}\n}\n\n",
		g.d.Name, g.d.Version.String())

	// Emit allowed argument key maps for methods with params.
	for _, m := range g.d.Methods {
		if len(m.Params) == 0 {
			continue
		}
		fmt.Fprintf(b, "var %sargKeys_%s = map[string]struct{}{\n", g.helperPrefix(), m.Name)
		for _, p := range m.Params {
			fmt.Fprintf(b, "\t%q: {},\n", p.Name)
		}
		b.WriteString("}\n\n")
	}
}

func (g *generator) emitEncodeDeclaredError(b *bytes.Buffer) {
	fmt.Fprintf(b, "func %sencodeErr(err error) (*wire.ErrorBody, bool, error) {\n", g.helperPrefix())
	for _, de := range g.d.Errors {
		goName := g.errorNames[de.Name]
		b.WriteString("\t{\n")
		fmt.Fprintf(b, "\t\tvar target *%s\n", goName)
		b.WriteString("\t\tif errors.As(err, &target) {\n")
		fmt.Fprintf(b, "\t\t\tif target == nil {\n\t\t\t\treturn nil, true, errors.New(%q)\n\t\t\t}\n", "provider returned typed-nil *"+goName)
		if de.Details == nil {
			fmt.Fprintf(b, "\t\t\treturn &wire.ErrorBody{Code: %q, Message: target.Message}, true, nil\n", de.Name)
		} else {
			fmt.Fprintf(b, "\t\t\td, encErr := (%s)(target.Details, 2)\n", g.encodeExpr(*de.Details))
			b.WriteString("\t\t\tif encErr != nil {\n\t\t\t\treturn nil, true, encErr\n\t\t\t}\n")
			fmt.Fprintf(b, "\t\t\treturn &wire.ErrorBody{Code: %q, Message: target.Message, Details: d}, true, nil\n", de.Name)
		}
		b.WriteString("\t\t}\n\t}\n")
	}
	b.WriteString("\treturn nil, false, nil\n}\n\n")
}

func (g *generator) emitNamedTypeCodec(b *bytes.Buffer, nt description.NamedType) {
	goName := g.typeNames[nt.Name]
	switch nt.Kind {
	case description.Enum:
		valsName := g.helperPrefix() + "enumVals_" + nt.Name
		fmt.Fprintf(b, "var %s = []%s{", valsName, goName)
		for i, v := range nt.Values {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(b, "%q", v)
		}
		b.WriteString("}\n\n")
		fmt.Fprintf(b, "func %sEncode_%s(v %s, _ int) (json.RawMessage, error) {\n\treturn _caravan.EncodeEnum(v, %s)\n}\n\n",
			g.helperPrefix(), nt.Name, goName, valsName)
		fmt.Fprintf(b, "func %sDecode_%s(raw json.RawMessage, _ int) (%s, error) {\n\treturn _caravan.DecodeEnum(raw, %s)\n}\n\n",
			g.helperPrefix(), nt.Name, goName, valsName)

	case description.Struct:
		keysName := g.helperPrefix() + "keys_" + nt.Name
		fmt.Fprintf(b, "var %s = map[string]struct{}{\n", keysName)
		for _, f := range nt.Fields {
			fmt.Fprintf(b, "\t%q: {},\n", f.Name)
		}
		b.WriteString("}\n\n")

		// Encoder.
		fmt.Fprintf(b, "func %sEncode_%s(v %s, depth int) (json.RawMessage, error) {\n", g.helperPrefix(), nt.Name, goName)
		b.WriteString("\tif depth >= _caravan.MaxDepth {\n\t\treturn nil, _caravan.ErrTooDeep\n\t}\n")
		if len(nt.Fields) == 0 {
			b.WriteString("\treturn _caravan.EncodeStruct(nil, depth)\n}\n\n")
		} else {
			fmt.Fprintf(b, "\t_fields := make([]_caravan.StructField, 0, %d)\n", len(nt.Fields))
			for _, f := range nt.Fields {
				goField := g.structField[nt.Name][f.Name]
				fmt.Fprintf(b, "\t{\n\t\t_raw, _err := (%s)(v.%s, depth+1)\n\t\tif _err != nil {\n\t\t\treturn nil, fmt.Errorf(\"field %%q: %%w\", %q, _err)\n\t\t}\n\t\t_fields = append(_fields, _caravan.StructField{Name: %q, Value: _raw})\n\t}\n",
					g.encodeExpr(f.Type), goField, f.Name, f.Name)
			}
			b.WriteString("\treturn _caravan.EncodeStruct(_fields, depth)\n}\n\n")
		}

		// Decoder.
		fmt.Fprintf(b, "func %sDecode_%s(raw json.RawMessage, depth int) (%s, error) {\n", g.helperPrefix(), nt.Name, goName)
		fmt.Fprintf(b, "\tvar _out %s\n", goName)
		b.WriteString("\tif depth >= _caravan.MaxDepth {\n\t\treturn _out, _caravan.ErrTooDeep\n\t}\n")
		b.WriteString("\t_fields, _err := _caravan.DecodeObject(raw)\n")
		b.WriteString("\tif _err != nil {\n\t\treturn _out, _err\n\t}\n")
		fmt.Fprintf(b, "\tif _err := _caravan.CheckStructKeys(_fields, %s); _err != nil {\n\t\treturn _out, _err\n\t}\n", keysName)
		for _, f := range nt.Fields {
			goField := g.structField[nt.Name][f.Name]
			if f.Required {
				fmt.Fprintf(b, "\t{\n\t\t_fRaw, _ok := _fields[%q]\n\t\tif !_ok {\n\t\t\treturn _out, fmt.Errorf(\"missing required field %%q\", %q)\n\t\t}\n\t\t_val, _err := (%s)(_fRaw, depth+1)\n\t\tif _err != nil {\n\t\t\treturn _out, fmt.Errorf(\"field %%q: %%w\", %q, _err)\n\t\t}\n\t\t_out.%s = _val\n\t}\n",
					f.Name, f.Name, g.decodeExpr(f.Type), f.Name, goField)
			} else {
				fmt.Fprintf(b, "\tif _fRaw, _ok := _fields[%q]; _ok {\n\t\t_val, _err := (%s)(_fRaw, depth+1)\n\t\tif _err != nil {\n\t\t\treturn _out, fmt.Errorf(\"field %%q: %%w\", %q, _err)\n\t\t}\n\t\t_out.%s = _val\n\t}\n",
					f.Name, g.decodeExpr(f.Type), f.Name, goField)
			}
		}
		b.WriteString("\treturn _out, nil\n}\n\n")
	}
}
