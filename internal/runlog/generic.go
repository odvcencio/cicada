package runlog

import (
	"encoding"
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	marshalerType     = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	textMarshalerType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
)

// maxGenericDepth stops a value that refers to itself. Below it generic
// returns nil, where encoding/json would return an error.
const maxGenericDepth = 64

// ordered is a JSON object that keeps the order of its keys, as
// encoding/json does for a struct.
type ordered struct {
	keys []string
	vals []any
}

func (o ordered) MarshalJSON() ([]byte, error) {
	buf := []byte{'{'}
	for i, k := range o.keys {
		if i > 0 {
			buf = append(buf, ',')
		}
		key, _ := json.Marshal(k)
		val, err := json.Marshal(o.vals[i])
		if err != nil {
			return nil, err
		}
		buf = append(buf, key...)
		buf = append(buf, ':')
		buf = append(buf, val...)
	}
	return append(buf, '}'), nil
}

// generic turns a value into data that json.Marshal writes the way it would
// write the original, except that every non-finite float becomes null and a
// value that refers to itself stops at depth 64 with null. Types with their
// own MarshalJSON or MarshalText are kept as they are.
func generic(v reflect.Value) any { return genericAt(v, 0) }

func genericAt(v reflect.Value, depth int) any {
	if !v.IsValid() || depth > maxGenericDepth {
		return nil
	}
	t := v.Type()
	if t.Implements(marshalerType) || t.Implements(textMarshalerType) {
		if v.Kind() == reflect.Pointer && v.IsNil() {
			return nil
		}
		return v.Interface()
	}
	switch v.Kind() {
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil
		}
		if v.Kind() == reflect.Float32 {
			return float32(f)
		}
		return f
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return genericAt(v.Elem(), depth+1)
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		if t.Elem().Kind() == reflect.Uint8 {
			return v.Interface() // bytes: left to encoding/json
		}
		out := make([]any, v.Len())
		for i := range out {
			out[i] = genericAt(v.Index(i), depth+1)
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		out := make(map[string]any, v.Len())
		for _, key := range v.MapKeys() {
			name, ok := mapKeyName(key)
			if !ok {
				return nil // encoding/json would fail on this key type
			}
			out[name] = genericAt(v.MapIndex(key), depth+1)
		}
		return out
	case reflect.Struct:
		return genericStruct(v, depth)
	case reflect.Chan, reflect.Func, reflect.Complex64, reflect.Complex128, reflect.UnsafePointer:
		return nil
	}
	return v.Interface()
}

// mapKeyName is the key as encoding/json writes it: a string, an integer in
// decimal, or the text of a TextMarshaler.
func mapKeyName(key reflect.Value) (string, bool) {
	if key.Kind() == reflect.String {
		return key.String(), true
	}
	if key.Type().Implements(textMarshalerType) {
		if key.Kind() == reflect.Pointer && key.IsNil() {
			return "", true
		}
		text, err := key.Interface().(encoding.TextMarshaler).MarshalText()
		return string(text), err == nil
	}
	switch key.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(key.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(key.Uint(), 10), true
	}
	return "", false
}

// field is one JSON field of a struct, after promotion from embedded structs.
type field struct {
	name      string
	tagged    bool
	omitEmpty bool
	omitZero  bool
	depth     int
	index     []int
}

// fieldCache holds the field list of each struct type, so a type is
// analysed once.
var fieldCache sync.Map // reflect.Type -> []field

// structFields lists the fields encoding/json would write, in its order:
// the fields of embedded structs are promoted, a shallower field hides a
// deeper one of the same name, and two equal names at the same depth hide
// each other unless exactly one has a tag. Embedded types are walked level
// by level and each type once, so types that embed pointers to each other
// cannot make the walk grow without bound.
func structFields(t reflect.Type) []field {
	if cached, ok := fieldCache.Load(t); ok {
		return cached.([]field)
	}
	type pending struct {
		t     reflect.Type
		index []int
	}
	var all []field
	visited := map[reflect.Type]bool{}
	level := []pending{{t, nil}}
	for depth := 0; len(level) > 0 && depth <= maxGenericDepth; depth++ {
		var next []pending
		for _, p := range level {
			if visited[p.t] {
				continue
			}
			visited[p.t] = true
			for i := 0; i < p.t.NumField(); i++ {
				f := p.t.Field(i)
				ft := f.Type
				if ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if f.Anonymous {
					if !f.IsExported() && ft.Kind() != reflect.Struct {
						continue
					}
				} else if !f.IsExported() {
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				parts := strings.Split(tag, ",")
				name := parts[0]
				fl := field{name: name, tagged: name != "", depth: depth, index: append(append([]int{}, p.index...), i)}
				for _, opt := range parts[1:] {
					switch opt {
					case "omitempty":
						fl.omitEmpty = true
					case "omitzero":
						fl.omitZero = true
					}
				}
				if f.Anonymous && name == "" && ft.Kind() == reflect.Struct {
					next = append(next, pending{ft, fl.index})
					continue
				}
				if fl.name == "" {
					fl.name = f.Name
				}
				all = append(all, fl)
			}
		}
		level = next
	}

	byName := map[string][]field{}
	var order []string
	for _, f := range all {
		if _, ok := byName[f.name]; !ok {
			order = append(order, f.name)
		}
		byName[f.name] = append(byName[f.name], f)
	}
	var out []field
	for _, name := range order {
		group := byName[name]
		best := group[0].depth
		for _, f := range group {
			if f.depth < best {
				best = f.depth
			}
		}
		var top []field
		for _, f := range group {
			if f.depth == best {
				top = append(top, f)
			}
		}
		if len(top) > 1 {
			var tagged []field
			for _, f := range top {
				if f.tagged {
					tagged = append(tagged, f)
				}
			}
			if len(tagged) != 1 {
				continue
			}
			top = tagged
		}
		out = append(out, top[0])
	}
	sort.SliceStable(out, func(i, j int) bool { return lessIndex(out[i].index, out[j].index) })
	fieldCache.Store(t, out)
	return out
}

func lessIndex(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func genericStruct(v reflect.Value, depth int) any {
	out := ordered{}
	for _, f := range structFields(v.Type()) {
		fv, ok := fieldByIndex(v, f.index)
		if !ok {
			continue
		}
		if f.omitEmpty && isEmptyValue(fv) || f.omitZero && fv.IsZero() {
			continue
		}
		out.keys = append(out.keys, f.name)
		out.vals = append(out.vals, genericAt(fv, depth+1))
	}
	return out
}

// fieldByIndex follows an index path through embedded structs, and reports
// false when it meets a nil embedded pointer.
func fieldByIndex(v reflect.Value, index []int) (reflect.Value, bool) {
	for i, x := range index {
		if i > 0 && v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Value{}, false
			}
			v = v.Elem()
		}
		v = v.Field(x)
	}
	return v, true
}

// isEmptyValue is encoding/json's rule for omitempty.
func isEmptyValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Interface, reflect.Pointer:
		return v.IsNil()
	}
	return false
}
