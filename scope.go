package validator

import (
	"reflect"
	"strings"
)

func (vd *Validation) srcLookup(name string) (reflect.Value, bool) {
	if vd.src == nil {
		return reflect.Value{}, false
	}
	return vd.src.lookup(name)
}

func (vd *Validation) rawData() any {
	if vd.src == nil {
		return nil
	}
	return vd.src.raw()
}

// resolveScoped resolves a cross-field name relative to scope first (a bare
// name among a nested field's siblings), then absolutely. Dotted names are
// already absolute, and a field never resolves to itself.
func (vd *Validation) resolveScoped(scope, name string) (reflect.Value, bool) {
	if dot := strings.LastIndex(scope, "."); dot >= 0 && !strings.Contains(name, ".") {
		if s := scope[:dot+1] + name; s != scope {
			if v, ok := vd.srcLookup(s); ok {
				return v, true
			}
		}
	}
	return vd.srcLookup(name)
}
