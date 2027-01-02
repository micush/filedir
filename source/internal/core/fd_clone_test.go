package core

import (
	"reflect"
	"testing"
)

// Every setting of the synced folders survives the copy that is shared between nodes: a field that clone forgets is lost.
func TestFilesCloneKeepsEverything(t *testing.T) {
	var fill func(reflect.Value)
	fill = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			v.SetString("x")
		case reflect.Int, reflect.Int64:
			v.SetInt(20)
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			fill(v.Index(0))
		case reflect.Map:
			v.Set(reflect.MakeMap(v.Type()))
			e := reflect.New(v.Type().Elem()).Elem()
			fill(e)
			v.SetMapIndex(reflect.ValueOf("k"), e)
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				fill(v.Field(i))
			}
		default:
			t.Fatalf("no value for a %s", v.Kind())
		}
	}
	all := reflect.TypeOf(FilesConfig{})
	for i := 0; i < all.NumField(); i++ {
		var one FilesConfig // each on its own: none of them may leave the whole looking empty
		fill(reflect.ValueOf(&one).Elem().Field(i))
		if got := one.clone(); got == nil || !reflect.DeepEqual(*got, one) {
			t.Errorf("%s is lost: %+v", all.Field(i).Name, got)
		}
	}
}
