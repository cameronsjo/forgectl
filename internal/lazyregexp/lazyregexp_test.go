package lazyregexp

import (
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// setUnderTest runs New the way the shipped binary does (false) or the way a
// test binary does (true).
func setUnderTest(t *testing.T, v bool) {
	t.Helper()
	old := underTest
	underTest = v
	t.Cleanup(func() { underTest = old })
}

func panics(f func()) (did bool) {
	defer func() { did = recover() != nil }()
	f()
	return false
}

func TestNew_BadPattern(t *testing.T) {
	if !underTest {
		t.Fatal("underTest = false in a test binary, so a bad pattern would not fail its package's tests")
	}
	if !panics(func() { New(`(`) }) {
		t.Error("New of a bad pattern did not panic in a test binary")
	}

	setUnderTest(t, false)
	var re *Regexp
	if panics(func() { re = New(`(`) }) {
		t.Fatal("New compiled the pattern outside a test binary; it must wait for first use")
	}
	for range 2 {
		if !panics(func() { re.MatchString("x") }) {
			t.Error("using a bad pattern did not panic")
		}
	}
}

// TestRegexp_ForwardsToRegexp calls every method Regexp has and the
// regexp.Regexp method of the same name, and compares the results.
func TestRegexp_ForwardsToRegexp(t *testing.T) {
	setUnderTest(t, false)
	const pattern, src = `(\w)(\d)`, "a1 b2 -- c3"
	lazy, eager := reflect.ValueOf(New(pattern)), reflect.ValueOf(regexp.MustCompile(pattern))
	if lazy.NumMethod() == 0 {
		t.Fatal("Regexp has no methods")
	}
	for i := range lazy.NumMethod() {
		name := lazy.Type().Method(i).Name
		got, want := lazy.Method(i), eager.MethodByName(name)
		if !want.IsValid() || got.Type() != want.Type() {
			t.Errorf("%s does not have regexp.Regexp's signature", name)
			continue
		}
		var args []reflect.Value
		for j := range got.Type().NumIn() {
			str := src
			if j > 0 {
				str = "$2$1"
			}
			switch in := got.Type().In(j); in.Kind() {
			case reflect.String:
				args = append(args, reflect.ValueOf(str))
			case reflect.Slice:
				args = append(args, reflect.ValueOf([]byte(str)))
			case reflect.Int:
				args = append(args, reflect.ValueOf(2))
			case reflect.Func:
				args = append(args, reflect.ValueOf(strings.ToUpper))
			default:
				t.Fatalf("%s: no test argument for a %s", name, in)
			}
		}
		g, w := got.Call(args)[0].Interface(), want.Call(args)[0].Interface()
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s = %v, want %v", name, g, w)
		}
	}
}

func TestRegexp_ConcurrentFirstUse(t *testing.T) {
	setUnderTest(t, false)
	re := New(`^a+$`)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if !re.MatchString("aaa") {
				t.Error("MatchString = false, want true")
			}
		})
	}
	wg.Wait()
}
