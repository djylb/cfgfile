package cfgfile

import (
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// secretTree keeps encoding/json's container representation, then walks
// the corresponding Go values so secret tags inside containers still apply.
// Encoding first also rejects cycles and preserves custom scalar encodings.
func secretTree(v reflect.Value, zero bool) (any, error) {
	x, _, err := secretTreeChanged(v, zero)
	return x, err
}

func secretTreeChanged(v reflect.Value, zero bool) (any, bool, error) {
	x, err := asTree(v.Interface())
	if err != nil {
		return nil, false, err
	}
	changed := false
	x, err = scrubSecrets(v, x, zero, &changed)
	return x, changed, err
}

func scrubSecrets(v reflect.Value, x any, zero bool, changed *bool) (any, error) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return x, nil
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		obj, ok := x.(map[string]any)
		if !ok {
			return x, nil // for example, a time encoded as a string
		}
		for _, m := range members(v.Type()) {
			old, present := obj[m.name]
			fv, ok := fieldOf(v, m.index)
			if !present || !ok {
				continue
			}
			var err error
			if m.secret {
				*changed = true
				switch {
				case zero:
					obj[m.name], err = zeroFieldTree(v.Type().FieldByIndex(m.index))
				case fv.IsZero():
					obj[m.name] = nil
				default:
					obj[m.name] = "[redacted]"
				}
			} else {
				obj[m.name], err = scrubSecrets(fv, old, zero, changed)
			}
			if err != nil {
				return nil, err
			}
		}
	case reflect.Slice, reflect.Array:
		arr, ok := x.([]any)
		if !ok {
			return x, nil // []byte is base64, and custom encoders may differ
		}
		for i := range min(len(arr), v.Len()) {
			var err error
			arr[i], err = scrubSecrets(v.Index(i), arr[i], zero, changed)
			if err != nil {
				return nil, err
			}
		}
	case reflect.Map:
		obj, ok := x.(map[string]any)
		if !ok {
			return x, nil
		}
		it := v.MapRange()
		for it.Next() {
			key, err := jsonMapKey(it.Key())
			if err != nil {
				return nil, err
			}
			if old, present := obj[key]; present {
				obj[key], err = scrubSecrets(it.Value(), old, zero, changed)
				if err != nil {
					return nil, err
				}
			}
		}
	default:
		return x, nil
	}
	return x, nil
}

var (
	errUnsupportedMapKey = errors.New("cfgfile: unsupported map key")
	errNilTextMapKey     = errors.New("cfgfile: nil text marshaler interface map key")
)

func jsonMapKey(v reflect.Value) (string, error) {
	var key string
	switch {
	case v.Kind() == reflect.String:
		key = v.String()
	case v.Type().Implements(reflect.TypeFor[encoding.TextMarshaler]()):
		if v.Kind() == reflect.Pointer && v.IsNil() {
			return "", nil
		}
		m, ok := reflect.TypeAssert[encoding.TextMarshaler](v)
		if !ok {
			// A nil interface has no concrete text marshaler.
			panic(errNilTextMapKey)
		}
		b, err := m.MarshalText()
		if err != nil {
			return "", err
		}
		key = string(b)
	case v.CanInt():
		key = strconv.FormatInt(v.Int(), 10)
	case v.CanUint():
		key = strconv.FormatUint(v.Uint(), 10)
	default:
		return "", fmt.Errorf("%w %v", errUnsupportedMapKey, v.Type())
	}
	if !utf8.ValidString(key) {
		// Match encoding/json's replacement of invalid UTF-8 in object keys.
		b, err := json.Marshal(key)
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(b, &key); err != nil {
			return "", err
		}
	}
	return key, nil
}

// formatFlagDefault removes nested secret defaults without changing the
// scalar text formats used by flags (notably durations and strings).
func formatFlagDefault(v reflect.Value) string {
	original := v
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct, reflect.Array, reflect.Slice, reflect.Map:
		if opaque(v.Type()) || v.IsZero() {
			return formatLeaf(original)
		}
	default:
		return formatLeaf(original)
	}
	x, changed, err := secretTreeChanged(v, true)
	if err != nil {
		return ""
	}
	if !changed {
		return formatLeaf(original)
	}
	b, err := json.Marshal(x)
	if err != nil {
		return ""
	}
	return string(b)
}

// containsSecret marks a composite flag/environment leaf as sensitive when
// its known element type contains a secret. The whole leaf is parsed at once,
// so parse errors and flag usage must not expose any part of that value.
func containsSecret(t reflect.Type, seen map[reflect.Type]bool) bool {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		if seen[t] {
			return false
		}
		if seen == nil {
			seen = make(map[reflect.Type]bool)
		}
		seen[t] = true
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return false
	}
	if seen == nil {
		seen = make(map[reflect.Type]bool)
	}
	seen[t] = true
	for _, m := range members(t) {
		if m.secret || containsSecret(m.typ, seen) {
			return true
		}
	}
	return false
}

// zeroFieldTree lets encoding/json apply the original field options to a
// typed zero. In particular, ,string changes the JSON representation of
// bools, numbers and strings, and custom encoders keep their own behavior.
// Template explicitly writes zero values, so omission options are removed.
func zeroFieldTree(field reflect.StructField) (any, error) {
	parts := strings.Split(field.Tag.Get("json"), ",")
	options := []string{"value"}
	for _, option := range parts[1:] {
		if option != "omitempty" && option != "omitzero" {
			options = append(options, option)
		}
	}
	wrapper := reflect.StructOf([]reflect.StructField{{
		Name: "Value", Type: field.Type,
		Tag: reflect.StructTag("json:" + strconv.Quote(strings.Join(options, ","))),
	}})
	b, err := marshal(reflect.New(wrapper).Interface())
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := jsonDecoder(b).Decode(&obj); err != nil {
		return nil, err
	}
	return obj["value"], nil
}
