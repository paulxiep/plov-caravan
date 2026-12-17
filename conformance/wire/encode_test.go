package wire

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"
)

// The tests here hold the writer against json.Marshal, byte for byte. A Go
// version that writes a value in another way fails them.

// written is what the writer makes of v, a panic being an error.
func written(v any) (raw []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	var w writer
	err = w.value(reflect.ValueOf(v), false)
	return w.out.Bytes(), err
}

func marshaled(v any) (raw []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return json.Marshal(v)
}

// outcome is how a value compares.
type outcome int

const (
	bothWrite outcome = iota
	bothRefuse
	// Only the writer refuses, for a struct type with two fields for one name:
	losesBoth   // json.Marshal leaves the name out
	losesSecond // json.Marshal gives the name to the first of them
)

// compare holds the writer against json.Marshal. The one difference allowed
// is a struct type that loses a field there.
func compare(t *testing.T, name string, v any) outcome {
	t.Helper()
	want, wantErr := marshaled(v)
	got, err := written(v)
	if clash := (*clashError)(nil); errors.As(err, &clash) {
		names := jsonNamesOf(clash.typ)
		switch {
		case !names.ambiguous(clash.name):
			t.Errorf("%s: %v, but one of them goes first", name, err)
		case !names.known(clash.name):
			return losesBoth
		}
		return losesSecond
	}
	if (err == nil) != (wantErr == nil) || err == nil && !bytes.Equal(got, want) {
		t.Errorf("%s: %T\n got %s, %v\nwant %s, %v", name, v, got, err, want, wantErr)
	}
	if wantErr != nil {
		return bothRefuse
	}
	return bothWrite
}

// jsonNames are the JSON names of a struct type, each with every way through
// embedded structs to a field that has it. The ways are walked one by one and
// not level by level, so that the result does not lean on fieldsOf.
type jsonNames struct {
	typ  reflect.Type
	ways map[string][]field
}

func jsonNamesOf(t reflect.Type) jsonNames {
	n := jsonNames{t, map[string][]field{}}
	var walk func(t reflect.Type, index []int, around []reflect.Type)
	walk = func(t reflect.Type, index []int, around []reflect.Type) {
		if slices.Contains(around, t) {
			return // an outer level has all its names
		}
		for i := range t.NumField() {
			at := append(slices.Clone(index), i)
			if inner, ok := promotes(t.Field(i)); ok {
				walk(inner, at, append(slices.Clone(around), t))
			} else if f, ok := newField(t.Field(i), at); ok {
				n.ways[f.name] = append(n.ways[f.name], f)
			}
		}
	}
	walk(t, nil, nil)
	for name := range n.ways {
		for other := range n.ways {
			if name != other && strings.EqualFold(name, other) {
				panic("known cannot tell " + name + " from " + other)
			}
		}
	}
	return n
}

// ambiguous is true where no field goes first among those nearest to the
// outside that have the name.
func (n jsonNames) ambiguous(name string) bool {
	nearest, all, tagged := math.MaxInt, 0, 0
	for _, f := range n.ways[name] {
		if len(f.index) < nearest {
			nearest, all, tagged = len(f.index), 0, 0
		}
		if len(f.index) == nearest {
			all++
			if f.tagged {
				tagged++
			}
		}
	}
	return tagged > 1 || tagged == 0 && all > 1
}

// known is true where encoding/json has a field for the name. It is asked
// through its decoder, which shares the encoder's list of fields but also
// takes a name in another letter case.
func (n jsonNames) known(name string) bool {
	dec := json.NewDecoder(strings.NewReader(`{` + strconv.Quote(name) + `:null}`))
	dec.DisallowUnknownFields()
	err := dec.Decode(reflect.New(n.typ).Interface())
	return err == nil || !strings.Contains(err.Error(), "unknown field")
}

// goAmbiguous is Go's own answer for the fields that have the name: their
// selector is ambiguous. applies is false where a tag makes Go's names say
// something else than the JSON names.
func (n jsonNames) goAmbiguous(name string) (ambiguous, applies bool) {
	for _, f := range n.ways[name] {
		found, ok := n.typ.FieldByName(f.goName)
		if !ok {
			return true, true
		}
		for _, way := range n.ways[name] {
			if slices.Equal(way.index, found.Index) {
				return false, true
			}
		}
	}
	return false, false
}

// Named types for the generator. Each kind of method receiver is there, and
// structs to embed whose names and tags conflict.
type (
	gJSON     string // MarshalJSON writes the string as it is
	gJSONPtr  string
	gText     string
	gTextPtr  string
	gBoth     string // MarshalJSON on *T, MarshalText on T
	gIntText  int
	gByte     byte
	gByteText byte
	gBytes    []byte
	gString   string
	gKey      struct{ S string }
	gZero     struct{ N int }
	gZeroPtr  struct{ N int }
	gZeroer   interface{ IsZero() bool }
	gLoop     struct {
		Next *gLoop `json:",omitempty"`
		Any  []gLoop
	}

	Ea struct {
		A int
		B string `json:"bb"`
		Ec
	}
	Eb struct {
		A int `json:"A"`
		C *string
		*Ec
		X string `json:"a<b>&"`
	}
	Ec struct {
		A    string
		D    float64 `json:",omitempty"`
		Name string  `json:"Name"`
		Ed
	}
	Ed struct {
		Name string
		B    int `json:"bb,string"`
		*Ea
	}
	eHidden    struct{ H, A int }
	eHiddenPtr struct{ P, A int }
	eHiddenInt int
	Ee         struct {
		eHidden
		*eHiddenPtr
		eHiddenInt
		A string `json:"-"`
	}
	Ef struct {
		eHidden `json:"hh"`
		*Ed     `json:",omitempty"`
	}
	Eint  int
	Eface interface{}
	// Deep is embedded twice through P and Q. encoding/json counts that for
	// the fields of Deep itself, and no longer one level below.
	Deeper struct{ Low string }
	Deep   struct {
		High string
		Deeper
	}
	P struct{ Deep }
	Q struct {
		*Deep
		Own int // reflect.StructOf does not embed a struct of one pointer
	}
	// Mid is embedded twice through Left and Right, and nothing in it but Low.
	Mid  struct{ Deeper }
	Left struct {
		Mid
		L int
	}
	Right struct {
		*Mid
		R int
	}
	Diamond struct {
		P
		Q
	}
)

func (x gJSON) MarshalJSON() ([]byte, error)     { return []byte(x), nil }
func (x *gJSONPtr) MarshalJSON() ([]byte, error) { return []byte(*x), nil }
func (x gText) MarshalText() ([]byte, error)     { return []byte("t:" + x), nil }
func (x *gTextPtr) MarshalText() ([]byte, error) { return []byte("p:" + *x), nil }
func (x *gBoth) MarshalJSON() ([]byte, error)    { return []byte(`{"both":1}`), nil }
func (x gBoth) MarshalText() ([]byte, error)     { return []byte("b:" + x), nil }
func (x gIntText) MarshalText() ([]byte, error)  { return fmt.Appendf(nil, "#%d", int(x)), nil }
func (x gByteText) MarshalText() ([]byte, error) { return []byte{'b', '0' + byte(x)%10}, nil }
func (x gKey) MarshalText() ([]byte, error)      { return []byte("k:" + x.S), nil }
func (x gZero) IsZero() bool                     { return x.N == 1 }
func (x *gZeroPtr) IsZero() bool                 { return x.N == 1 }

func ptrTo[T any](x T) *T { return &x }

func TestWriterMatchesJSONMarshal(t *testing.T) {
	type unnamed = struct{ A int }
	low := "low"
	counts := map[outcome]int{}
	for i, v := range []any{
		// Scalars and their edges.
		true, int8(-128), uint64(math.MaxUint64), uintptr(7), int64(math.MinInt64),
		0.0, math.Copysign(0, -1), 1e-6, 9.99999e-7, 1e-7, 1e20, 1e21, 1.5e300, 5e-324, 123456789.125, -1e-9, 1e-10, math.MaxFloat64,
		float32(1e-6), float32(9.9e-7), float32(1e21), float32(9.9e20), float32(0.1), float32(math.MaxFloat32), float32(1e-45),
		math.NaN(), math.Inf(1), float32(math.Inf(-1)), []float64{math.NaN()},
		"", "plain", "\x00\x1f\x7f\b\f\n\r\t\"\\/", "<a>&'", "\u2028\u2029\u2027\u202a", "\uFFFD", "é\U0001F600",
		json.Number(""), json.Number("1.50e+07"), json.Number("01"), json.Number(" 1"), json.Number("x"), []json.Number{"-0"},
		// Bytes, arrays, nil containers.
		[]byte(nil), []byte{}, []byte("\xff\x00"), gBytes{1}, gBytes(nil), [3]byte{1, 2}, []gByte{1, 2}, []gByteText{1}, [0]int{}, [2][]int{},
		[]int(nil), []int{}, map[string]int(nil), map[string]int{}, (*int)(nil), []any{nil, (*int)(nil), []any(nil)}, [][]byte{nil, {}, {1}},
		// Maps.
		map[string]int{"b": 1, "a": 2, "<": 3, "\u2028": 4, "é": 5, "\uFFFD": 6, "": 7}, map[int]string{10: "a", 9: "b", -1: "c"},
		map[uint8]int{200: 1, 30: 2}, map[gText]int{"x": 1}, map[gIntText]int{2: 1, 10: 1}, map[gKey]int{{"b"}: 1, {"a"}: 2},
		map[*gKey]int{nil: 1}, map[*gKey]int{{"a"}: 1}, map[encoding.TextMarshaler]int{gIntText(1): 1}, map[encoding.TextMarshaler]int{nil: 1},
		map[float64]int{1: 1}, map[float64]int(nil), map[bool]int{}, map[any]int{"a": 1}, map[[1]string]int{}, map[unnamed]int{{1}: 1},
		// Methods, with and without an address.
		gJSON(` { "a" : "<\u2028>" , "b":[ ] } `), gJSON(``), gJSON(`1,2`), gJSON(`"\ud800"`), gJSON(`{"a":1,"a":2}`), gJSON(`nul`),
		gJSONPtr(`1`), ptrTo(gJSONPtr(`1`)), []gJSONPtr{`1`}, [1]gJSONPtr{`1`}, &[1]gJSONPtr{`1`}, map[string]gJSONPtr{"a": `1`},
		gTextPtr("<"), []gTextPtr{"<"}, struct{ F gTextPtr }{"<"}, &struct{ F gTextPtr }{"<"}, gBoth("x"), []gBoth{"x"}, []any{ptrTo(gBoth("x"))},
		json.RawMessage(nil), json.RawMessage{}, json.RawMessage(`[1 , 2]`), &struct{ R json.RawMessage }{}, Bytes(nil), Bytes{0xff},
		[]json.Marshaler{nil, gJSON(`1`), (*gJSONPtr)(nil)}, time.Unix(0, 0).UTC(), big.NewInt(7), []big.Int{*big.NewInt(7)}, big.NewFloat(1.5),
		// Tags.
		struct {
			A int `json:"-"`
			B int `json:"-,"`
			C int `json:"a\"b"`
			D int `json:"a'b"`
			E int `json:"a b"`
			F int `json:"é<&>"`
			G int `json:"a\\b"`
			H int `json:""`
			I int `json:" "`
			J int `json:",unknown"`
			L int `json:"\u2028"`
			M int `json:"!#$%&()*+-./:;<=>?@[]^_{|}~"`
			N int `xml:"n"`
			o int
		}{},
		struct{ A, B int }{1, 2}, struct{ a int }{1},
		struct {
			A [0]int  `json:",omitempty"`
			B []int   `json:",omitempty"`
			C unnamed `json:",omitempty"`
			D *int    `json:",omitempty"`
			E any     `json:",omitempty"`
			F any     `json:",omitempty"`
			G bool    `json:",omitempty"`
			H [1]int  `json:",omitempty"`
			I float32 `json:",omitempty"`
		}{F: 0},
		struct {
			A unnamed   `json:",omitzero"`
			B time.Time `json:",omitzero"`
			C gZero     `json:",omitzero"`
			D gZero     `json:",omitzero"`
			E gZeroPtr  `json:",omitzero"`
			F gZeroPtr  `json:",omitzero"`
			G *gZero    `json:",omitzero"`
			H *gZeroPtr `json:",omitzero"`
			I gZeroer   `json:",omitzero"`
			J gZeroer   `json:",omitzero"`
			K gZeroer   `json:",omitzero"`
			L []int     `json:",omitzero"`
			M []int     `json:",omitempty,omitzero"`
			N [2]int    `json:",omitzero"`
			O any       `json:",omitzero"`
		}{D: gZero{1}, F: gZeroPtr{1}, H: &gZeroPtr{1}, J: (*gZero)(nil), K: gZero{2}, L: []int{}, M: []int{}, O: 0},
		struct {
			A int         `json:",string"`
			B *int        `json:",string"`
			C *string     `json:",string"`
			D string      `json:",string"`
			E json.Number `json:",string"`
			F bool        `json:",string"`
			G float64     `json:",string"`
			H float32     `json:",string,omitempty"`
			I []int       `json:",string"`
			J any         `json:",string"`
			K gText       `json:",string"`
			L **int       `json:",string"`
			M gString     `json:",string"`
			N [1]int      `json:",string"`
			O uint8       `json:",string"`
			P gJSON       `json:",string"`
			Q *int        `json:",string"`
		}{B: ptrTo(1), C: ptrTo("\"<\u2028\uFFFD"), D: "\\a\n", E: "", G: 1e30, J: 1, L: ptrTo(ptrTo(1)), M: "é", P: `1`},
		struct {
			A int
			B int `json:"a"` // another name than A
		}{1, 2},
		// Embedding.
		Ea{}, &Eb{Ec: &Ec{A: "x"}}, Ec{Ed: Ed{Ea: &Ea{A: 1}}}, Ed{Ea: &Ea{Ec: Ec{D: 1}}}, Ee{eHiddenInt: 1}, Ee{eHiddenPtr: &eHiddenPtr{P: 1}},
		Ef{}, Ef{Ed: &Ed{B: 2}}, Diamond{P: P{Deep{High: "h", Deeper: Deeper{low}}}}, struct{ Eint }{1}, struct{ Eface }{Eface(1)},
		struct {
			Ea
			Eb
		}{}, struct {
			Ea
			*Eb
		}{}, struct {
			Ea
			A string
		}{},
		struct {
			Ed
			*Ec
			Name string `json:"bb"`
		}{}, struct{ time.Time }{}, struct{ gJSON }{gJSON: `1`}, struct{ eHiddenInt }{1},
		struct {
			gJSON
			gText
		}{`1`, "a"}, struct {
			gJSON `json:"n"`
			gText
		}{`1`, "a"},
		// What cannot be written, and where it does not matter.
		make(chan int), func() {}, complex(1, 1), unsafe.Pointer(&low), []chan int{}, []chan int{nil}, [0]func(){},
		struct{ C chan int }{}, struct {
			C chan int `json:",omitempty"`
		}{}, struct{ C *chan int }{}, struct{ c chan int }{}, map[string]chan int{},
		// Recursive types.
		gLoop{Next: &gLoop{Any: []gLoop{{}}}}, ptrTo(any(ptrTo(any(ptrTo(1))))),
	} {
		for _, form := range []any{v, &v, []any{v}, map[string]any{"k": v}, addressable(v), struct{ F any }{v}} {
			counts[compare(t, fmt.Sprintf("value %d", i), form)]++
		}
	}
	if counts[bothWrite] < 600 || counts[bothRefuse] < 100 || counts[losesBoth] != 5*6 || counts[losesSecond] != 0 {
		t.Errorf("%v: the table does not cover all outcomes", counts)
	}
}

// addressable is a pointer to a copy of v with v's own type.
func addressable(v any) any {
	p := reflect.New(reflect.TypeOf(v))
	p.Elem().Set(reflect.ValueOf(v))
	return p.Interface()
}

// generator makes types and values.
type generator struct{ *rand.Rand }

func pick[T any](g generator, from []T) T { return from[g.IntN(len(from))] }

var (
	leafTypes = []reflect.Type{
		reflect.TypeFor[string](), reflect.TypeFor[string](), reflect.TypeFor[gString](), reflect.TypeFor[bool](), reflect.TypeFor[int](),
		reflect.TypeFor[int8](), reflect.TypeFor[uint16](), reflect.TypeFor[uintptr](), reflect.TypeFor[float32](), reflect.TypeFor[float64](),
		reflect.TypeFor[json.Number](), reflect.TypeFor[json.RawMessage](), reflect.TypeFor[[]byte](), reflect.TypeFor[gBytes](),
		reflect.TypeFor[[2]byte](), reflect.TypeFor[[]gByteText](), reflect.TypeFor[any](), reflect.TypeFor[any](), reflect.TypeFor[json.Marshaler](),
		reflect.TypeFor[encoding.TextMarshaler](), reflect.TypeFor[gJSON](), reflect.TypeFor[gJSONPtr](), reflect.TypeFor[gText](),
		reflect.TypeFor[gTextPtr](), reflect.TypeFor[gBoth](), reflect.TypeFor[gIntText](), reflect.TypeFor[gZero](), reflect.TypeFor[gZeroPtr](),
		reflect.TypeFor[gZeroer](), reflect.TypeFor[time.Time](), reflect.TypeFor[gLoop](), reflect.TypeFor[Ea](), reflect.TypeFor[Ee](),
		reflect.TypeFor[Diamond](), reflect.TypeFor[chan int](), reflect.TypeFor[Bytes](),
	}
	embedTypes = []reflect.Type{
		reflect.TypeFor[Ea](), reflect.TypeFor[Eb](), reflect.TypeFor[Ec](), reflect.TypeFor[Ed](), reflect.TypeFor[Ee](), reflect.TypeFor[Ef](),
		reflect.TypeFor[P](), reflect.TypeFor[Q](), reflect.TypeFor[Deep](), reflect.TypeFor[Deeper](), reflect.TypeFor[Diamond](), reflect.TypeFor[Eint](),
	}
	keyTypes = []reflect.Type{
		reflect.TypeFor[string](), reflect.TypeFor[string](), reflect.TypeFor[gString](), reflect.TypeFor[gText](), reflect.TypeFor[gTextPtr](),
		reflect.TypeFor[int](), reflect.TypeFor[uint8](), reflect.TypeFor[gIntText](), reflect.TypeFor[gKey](), reflect.TypeFor[*gKey](),
		reflect.TypeFor[encoding.TextMarshaler](), reflect.TypeFor[bool](),
	}
	interfaceValues = []any{gJSON(`[1]`), ptrTo(gJSONPtr(`{"z" : 1}`)), (*gJSONPtr)(nil), gIntText(3), gText("<"), ptrTo(gTextPtr("y")), gZero{1}, &gZeroPtr{2}, (*gZeroPtr)(nil)}
	texts           = []string{"", "a", "<b>&", "é", "\u2028x\u2029", "\uFFFD", "\"\\\n\x01\x7f", "\U0001F600", "long text without anything special in it"}
	jsonTexts       = []string{`1`, ` [ 1 , "<" ] `, `{"a":1,"a":"\ud800"}`, `"\u2028"`, `null`, `"\ufffd"`, ``, `{`, `1 2`}
	numbers         = []string{"", "0", "-1.5e+9", "7", "1e999", "+1", "abc"}
	floats          = []float64{0, 1, -1.5, 1e-7, 1e-6, 1e21, 1e20, 0.1, math.MaxFloat32, 5e-324, math.Inf(1)}
	tagNames        = []string{"", "", "aa", "bb", "A", "Name", "x<y", "öé", `q"`, "with space", "-"}
	tagOptions      = []string{"", "", ",omitempty", ",omitzero", ",string", ",omitempty,string", ",omitzero,omitempty,string", ",", ", string"}
	fieldNames      = []string{"A", "B", "C", "D", "Name", "Low", "High", "É"}
)

func (g generator) typ(depth int) reflect.Type {
	if depth == 0 || g.IntN(3) == 0 {
		return pick(g, leafTypes)
	}
	switch g.IntN(6) {
	case 0:
		return reflect.PointerTo(g.typ(depth - 1))
	case 1:
		return reflect.SliceOf(g.typ(depth - 1))
	case 2:
		return reflect.ArrayOf(g.IntN(3), g.typ(depth-1))
	case 3:
		return reflect.MapOf(pick(g, keyTypes), g.typ(depth-1))
	}
	return g.structure(depth)
}

func (g generator) structure(depth int) (made reflect.Type) {
	var fields []reflect.StructField
	used := map[string]bool{}
	if g.IntN(8) == 0 { // together, or Low is hardly ever ambiguous through Mid
		for _, t := range []reflect.Type{reflect.TypeFor[Left](), reflect.TypeFor[*Right]()} {
			name := withoutPointer(t).Name()
			fields, used[name] = append(fields, reflect.StructField{Name: name, Type: t, Anonymous: true}), true
		}
	}
	for range g.IntN(7) {
		f := reflect.StructField{Name: pick(g, fieldNames)}
		switch g.IntN(8) {
		case 0, 1, 2:
			f.Type = pick(g, embedTypes)
			f.Name, f.Anonymous = f.Type.Name(), true
			if f.Type.Kind() == reflect.Struct && g.IntN(2) == 0 {
				f.Type = reflect.PointerTo(f.Type)
			}
		case 3:
			f.Name, f.PkgPath, f.Type = "unexported", "example.org/p", reflect.TypeFor[string]()
		default:
			f.Type = g.typ(depth - 1)
		}
		if used[f.Name] {
			continue
		}
		used[f.Name] = true
		if g.IntN(3) > 0 {
			f.Tag = reflect.StructTag(fmt.Sprintf("json:%q", pick(g, tagNames)+pick(g, tagOptions)))
		}
		fields = append(fields, f)
	}
	return reflect.StructOf(fields)
}

// fill gives v, which can be set, a random value.
func (g generator) fill(v reflect.Value, depth int) {
	if g.IntN(6) == 0 {
		return // zero
	}
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(g.IntN(2) == 0)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(int64(g.Uint64()) >> g.IntN(64))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v.SetUint(g.Uint64() >> g.IntN(64))
	case reflect.Float32, reflect.Float64:
		f := pick(g, floats)
		if g.IntN(2) == 0 {
			f = math.Float64frombits(g.Uint64())
		}
		v.SetFloat(f)
	case reflect.String:
		switch v.Type() {
		case reflect.TypeFor[json.Number]():
			v.SetString(pick(g, numbers))
		case reflect.TypeFor[gJSON](), reflect.TypeFor[gJSONPtr]():
			v.SetString(pick(g, jsonTexts))
		default:
			v.SetString(pick(g, texts))
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		if depth > 0 {
			g.fill(v.Elem(), depth-1)
		}
	case reflect.Interface:
		if v.NumMethod() > 0 {
			if x := reflect.ValueOf(pick(g, interfaceValues)); x.Type().Implements(v.Type()) {
				v.Set(x)
			}
			return
		}
		x := reflect.New(g.typ(max(depth-1, 0))).Elem()
		g.fill(x, max(depth-1, 0))
		v.Set(x)
	case reflect.Slice:
		if v.Type() == reflect.TypeFor[json.RawMessage]() {
			v.SetBytes([]byte(pick(g, jsonTexts)))
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), g.IntN(4), 4))
		g.fillItems(v, depth)
	case reflect.Array:
		g.fillItems(v, depth)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		size := g.IntN(4)
		if k := v.Type().Key().Kind(); k == reflect.Pointer || k == reflect.Interface {
			size = min(size, 1) // two such keys may have one text
		}
		for range size {
			key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			g.fill(key, 1)
			g.fill(value, max(depth-1, 0))
			v.SetMapIndex(key, value)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Unix(g.Int64N(1e9), 5).UTC()))
			return
		}
		for i := range v.NumField() {
			if v.Field(i).CanSet() && depth > 0 {
				g.fill(v.Field(i), depth-1)
			}
		}
	}
}

func (g generator) fillItems(v reflect.Value, depth int) {
	for i := range v.Len() {
		g.fill(v.Index(i), max(depth-1, 0))
	}
}

func TestWriterMatchesJSONMarshalOnGeneratedValues(t *testing.T) {
	g := generator{rand.New(rand.NewPCG(2, 17))}
	counts, types, structs, byTag := map[outcome]int{}, map[outcome]int{}, 0, 0
	for range 20_000 {
		typ := g.typ(4)
		if g.IntN(2) == 0 {
			typ = g.structure(4)
			structs++
		}
		// The type alone decides, whatever its values hold.
		if typ.Kind() == reflect.Struct && !typ.Implements(marshalerType) && !typ.Implements(textMarshalerType) {
			names, kind := jsonNamesOf(typ), bothWrite
			for name := range names.ways {
				known, ambiguous := names.known(name), names.ambiguous(name)
				if !known && !ambiguous {
					t.Errorf("%s: json.Marshal leaves out %q", typ, name)
				}
				if !known {
					kind = losesBoth
				} else if ambiguous {
					if kind == bothWrite {
						kind = losesSecond
					}
					if selector, applies := names.goAmbiguous(name); !applies {
						byTag++
					} else if !selector {
						t.Errorf("%s: Go has one field for %q", typ, name)
					}
				}
			}
			types[kind]++
			if refused := typeInfoOf(typ).clash != nil; refused != (kind != bothWrite) {
				t.Errorf("%s: refused: %v, want %v", typ, refused, kind != bothWrite)
			}
		}
		for range 2 {
			p := reflect.New(typ)
			g.fill(p.Elem(), 5)
			for _, v := range []any{p.Interface(), []any{p.Elem().Interface()}} {
				counts[compare(t, "generated", v)]++
			}
			if t.Failed() {
				t.Fatalf("type %s", typ)
			}
		}
	}
	t.Logf("%d values written by both, %d refused by both; refused by the writer only: %d where json.Marshal leaves the name out, %d where it writes the first",
		counts[bothWrite], counts[bothRefuse], counts[losesBoth], counts[losesSecond])
	t.Logf("%d types made as structs; struct types that lose a name: %d, that lose the second field: %d, with %d of those names outside what Go's selectors say",
		structs, types[losesBoth], types[losesSecond], byTag)
	if counts[bothWrite] < 40_000 || counts[bothRefuse] < 4_000 || counts[losesBoth] < 1_000 || counts[losesSecond] < 1_000 {
		t.Errorf("%v: too few to mean anything", counts)
	}
}

// The writer leaves these to encoding/json, so a comparison with json.Marshal
// would not notice a change in them.
func TestWhatTheWriterLeavesToEncodingJSON(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{"\x00\b\f\n\r\t\x1f\"\\/\x7f", `"\u0000\b\f\n\r\t\u001f\"\\/` + "\x7f" + `"`},
		{"<>&'\u2028\u2029\uFFFD\u00e9", `"\u003c\u003e\u0026'\u2028\u2029` + "\uFFFD\u00e9\""},
		{1e21, "1e+21"}, {1e-7, "1e-7"}, {5e-324, "5e-324"}, {1.25e-10, "1.25e-10"}, {float32(3.4e38), "3.4e+38"},
		{json.Number(""), "0"}, {json.Number("1.0E+2"), "1.0E+2"},
		{json.RawMessage(" [ 1 , \"<\u2028\" ] "), `[1,"\u003c\u2028"]`},
	} {
		if got, err := json.Marshal(tc.value); err != nil || string(got) != tc.want {
			t.Errorf("json.Marshal: got %s, %v, want %s", got, err, tc.want)
		}
		if got, err := written(tc.value); err != nil || string(got) != tc.want {
			t.Errorf("writer: got %s, %v, want %s", got, err, tc.want)
		}
	}
}

func TestWriterNamesThePlaceNotTheValue(t *testing.T) {
	long := map[string]any{"k": "\xff"}
	for range 100 {
		long = map[string]any{"hidden": []any{long}}
	}
	for _, tc := range []struct {
		argument any
		want     string
	}{
		{"hidden\xff", "args.a: text is not valid UTF-8"},
		{map[string]any{"hidden": []Ea{{}, {B: "hidden\xff"}}}, "args.a[][1].B: text is not valid UTF-8"},
		{struct{ F map[string]int }{map[string]int{"hidden\xff": 1}}, "args.a.F (a map key): text is not valid UTF-8"},
		{[]json.Number{"hidden"}, "args.a[0]: json: a json.Number that holds no number"},
		{long, "args.a[][0][][0][][0][][0]...: text is not valid UTF-8"},
	} {
		_, err := encodeMessage(map[string]any{"args": map[string]any{"a": tc.argument}}, 2)
		if err == nil || err.Error() != tc.want {
			t.Errorf("got %v, want %s", err, tc.want)
		}
	}
}

// The writer refuses the 257th level itself, before the check of the finished
// message would, and so never goes on into a value without end.
func TestWriterCountsDepth(t *testing.T) {
	type level struct{ L any }
	wrap := []func(any) any{
		func(v any) any { return []any{v} },
		func(v any) any { return map[int]any{1: v} },
		func(v any) any { return &level{v} },
		func(v any) any { return [1]any{&v} },
	}
	var v any = 1
	for depth := 1; depth <= 257; depth++ {
		v = wrap[depth%len(wrap)](v)
		_, err := written(v)
		if fits := depth <= 256; fits != (err == nil) || !fits && !errors.Is(err, errTooDeep) {
			t.Errorf("depth %d: got %v", depth, err)
		}
	}
}

// Structs with two fields for one name, by the name. Same-level fields
// conflict with a tag or without, through one embedded struct or several.
type (
	tagN struct {
		X int `json:"nn"`
	}
	tagN2 struct {
		Y int `json:"nn"`
	}
	plainN struct{ N int }
	pairN  struct{ N string }
	twice  struct{ Deep }
	again  struct{ Deep }

	twiceMid    struct{ Mid }
	againMid    struct{ Mid }
	twiceDeeper struct{ twiceMid }
	againDeeper struct{ twiceMid }
)

func TestWriterRefusesTwoFieldsWithOneName(t *testing.T) {
	for _, tc := range []struct {
		value any
		name  string // "" where one field goes first
		kind  outcome
	}{
		{struct {
			tagN
			*tagN2
		}{}, "nn", losesBoth},
		{struct {
			*tagN
			*tagN2
		}{}, "nn", losesBoth}, // nothing to write, as it happens
		{struct {
			plainN
			pairN
		}{}, "N", losesBoth},
		{struct {
			twice
			again
		}{}, "High", losesBoth},
		{struct {
			A, B any
			tagN
			*tagN2
			plainN
			pairN
		}{}, "N", losesBoth},
		{struct {
			In struct {
				plainN
				pairN
			}
		}{}, "N", losesBoth},
		{[]any{map[string]any{"k": &struct {
			plainN
			pairN
		}{}}}, "N", losesBoth},

		// The one struct that has the name is embedded once, but one around it
		// twice. Go calls the selector ambiguous; json.Marshal writes "first".
		{struct {
			twiceMid
			againMid
		}{twiceMid{Mid{Deeper{"first"}}}, againMid{Mid{Deeper{"second"}}}}, "Low", losesSecond},
		{struct {
			twiceDeeper
			againDeeper
		}{twiceDeeper{twiceMid{Mid{Deeper{"first"}}}}, againDeeper{twiceMid{Mid{Deeper{"second"}}}}}, "Low", losesSecond},
		{struct {
			twiceMid
			againMid
			Low string // goes first
		}{Low: "outer"}, "", bothWrite},
		{struct {
			N int
			plainN
			pairN
		}{}, "", bothWrite}, // an outer level has it
		{struct {
			N int `json:"nn"`
			tagN
			*tagN2
		}{}, "", bothWrite}, // so here
		{struct {
			plainN
			Y int `json:"N"`
		}{}, "", bothWrite}, //
		{struct {
			plainN
			pairN
			tagged
		}{}, "", bothWrite}, // one of them has a tag
		{struct {
			In *struct {
				plainN
				pairN
			}
		}{}, "", bothWrite}, // no value of the type
		{[]struct {
			plainN
			pairN
		}{}, "", bothWrite}, // nor here
		{struct {
			plainN
			pairN
			gJSON
		}{gJSON: `1`}, "", bothWrite}, // it writes itself
	} {
		if got := compare(t, "", tc.value); got != tc.kind {
			t.Errorf("%T: compares as %d, want %d", tc.value, got, tc.kind)
		}
		_, err := encodeMessage(map[string]any{"args": map[string]any{"a": tc.value}}, 2)
		if tc.name == "" {
			if err != nil {
				t.Errorf("%T: %v", tc.value, err)
			}
			continue
		}
		clash := (*clashError)(nil)
		if !errors.As(err, &clash) || clash.name != tc.name ||
			!strings.HasSuffix(err.Error(), fmt.Sprintf(": type %s has more than one field named %q in JSON", clash.typ, tc.name)) {
			t.Errorf("%T: got %v, want the type and the name %q", tc.value, err, tc.name)
		}
	}
}

type tagged struct {
	Z int `json:"N"`
}
