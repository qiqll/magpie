package provider

import (
	"reflect"
	"testing"
)

// A held list is shared by the request's callers: one that changes a key
// of its copy (SetKeyOn through Find) leaves the others' as they were.
func TestHeldAllUnshared(t *testing.T) {
	n := 3
	p := Provider{ID: "a", Keys: []KeyAccount{{Name: "k"}}, Headers: map[string]string{"h": "1"},
		Models: []string{"m"}, AccountModels: map[string][]string{"x": {"m"}}, MaxConcurrency: &n}
	q := p.clone()
	q.Keys[0].Name = "changed"
	q.Headers["h"] = "2"
	q.Models[0] = "n"
	q.AccountModels["x"][0] = "n"
	*q.MaxConcurrency = 9
	if p.Keys[0].Name != "k" || p.Headers["h"] != "1" || p.Models[0] != "m" || p.AccountModels["x"][0] != "m" || n != 3 {
		t.Fatalf("clone shares with the original: %+v", p)
	}
}

// Every map, slice and pointer of a Provider is copied by clone, but the
// sign-in's runtime (Account): a field added to Provider and not to clone
// is shared with the record read, so Edit's was moves with its now and
// the change is never seen (upstream's Resolve, from the CLI's
// "provider set", went unsaved so).
func TestCloneSharesNoField(t *testing.T) {
	var p Provider
	v := reflect.ValueOf(&p).Elem()
	ty := v.Type()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.Map:
			m := reflect.MakeMap(f.Type())
			m.SetMapIndex(reflect.Zero(f.Type().Key()), reflect.Zero(f.Type().Elem()))
			f.Set(m)
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
		}
	}
	q := reflect.ValueOf(p.clone())
	for i := 0; i < v.NumField(); i++ {
		name := ty.Field(i).Name
		if name == "Account" {
			continue // the sign-in's runtime stays shared
		}
		a, b := v.Field(i), q.Field(i)
		switch a.Kind() {
		case reflect.Map, reflect.Slice, reflect.Pointer:
			if a.UnsafePointer() == b.UnsafePointer() {
				t.Errorf("clone shares Provider.%s with the original", name)
			}
		}
	}
}
