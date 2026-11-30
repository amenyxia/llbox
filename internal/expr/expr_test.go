package expr

import (
	"reflect"
	"strings"
	"testing"
)

func facts() Env {
	return Env{
		"os":   "linux",
		"arch": "amd64",
		"cpu":  map[string]any{"threads": 16, "cores": 8},
		"gpus": []any{
			map[string]any{"index": 0, "vendor": "nvidia", "cuda_arch": "89"},
			map[string]any{"index": 1, "vendor": "nvidia", "cuda_arch": "86"},
		},
		"sdk":   map[string]any{"cuda": "12.8"},
		"tools": map[string]any{"cmake": "/usr/bin/cmake", "cxx": "/usr/bin/c++"},
		"ratio": 1.5,
	}
}

func TestEval(t *testing.T) {
	empty := Env{"gpus": []any{}, "tools": map[string]any{}}
	tests := []struct {
		name string
		src  string
		env  Env
		want any
	}{
		{"arith", "1 + 2", nil, 3},
		{"wrapped", " ${{ os == 'linux' }} ", facts(), true},
		{"unknown ident", "nope", nil, nil},
		{"unknown member", "nope.deeper.still", nil, nil},
		{"missing map key", "tools.nvcc", facts(), nil},
		{"missing key empty map", "tools.nvcc", empty, nil},
		{"tools present", "tools.cmake", facts(), "/usr/bin/cmake"},
		{"any true", "any(gpus, .vendor == 'nvidia')", facts(), true},
		{"any pipe", "gpus | any(.vendor == 'amd')", facts(), false},
		{"any empty", "any(gpus, .vendor == 'nvidia')", empty, false},
		{"any nil list", "any(gpus, .vendor == 'nvidia')", Env{}, false},
		{"map arch", "map(gpus, .cuda_arch)", facts(), []any{"89", "86"}},
		{"join", "join(map(gpus, .cuda_arch), ';')", facts(), "89;86"},
		{"join ints", "join([1,2,3], ',')", nil, "1,2,3"},
		{"truthy and string", "tools.cmake && tools.cxx", facts(), true},
		{"truthy and nil", "tools.cmake && tools.ninja", facts(), false},
		{"or nil", "tools.ninja || tools.cmake", facts(), true},
		{"not nil", "!tools.ninja", facts(), true},
		{"not string", "!tools.cmake", facts(), false},
		{"cond string", "tools.cmake && tools.cxx ? 'build' : 'prebuilt'", facts(), "build"},
		{"cond nil", "tools.ninja ? 'a' : 'b'", facts(), "b"},
		{"first", "first(gpus).vendor", facts(), "nvidia"},
		{"first empty", "first([])", nil, nil},
		{"first nil", "first(nothing)", nil, nil},
		{"default nil", "default(tools.ninja, 'x')", facts(), "x"},
		{"default empty", "default('', 'x')", nil, "x"},
		{"default keep", "default('y', 'x')", nil, "y"},
		{"has", "has(tools, 'cmake')", facts(), true},
		{"has missing", "has(tools, 'ninja')", facts(), false},
		{"has nil", "has(nothing, 'a')", nil, false},
		{"basename", "basename('/usr/bin/cmake')", nil, "cmake"},
		{"basename win", `basename('C:\\tools\\cmake.exe')`, nil, "cmake.exe"},
		{"version_gte", "version_gte(sdk.cuda, '12.4')", facts(), true},
		{"version_gte numeric", "version_gte('12.8', '12.10')", nil, false},
		{"version_gte equal", "version_gte('v1.2', '1.2.0')", nil, true},
		{"version_gte nil", "version_gte(sdk.rocm, '6.0')", facts(), false},
		{"match_asset", "match_asset([os, arch, 'CUDA'])", facts(), "*linux*amd64*cuda*"},
		{"nil compare", "sdk.rocm == nil", facts(), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Eval(tc.src, tc.env)
			if err != nil {
				t.Fatalf("Eval(%q): %v", tc.src, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Eval(%q) = %#v (%T), want %#v", tc.src, got, got, tc.want)
			}
		})
	}
}

func TestEvalBool(t *testing.T) {
	tests := []struct {
		src  string
		want bool
	}{
		{"nothing", false}, {"''", false}, {"0", false}, {"false", false}, {"[]", false},
		{"true", true}, {"1", true}, {"'x'", true}, {"[1]", true}, {"tools.cmake", true},
		{"tools.nvcc", false}, {"any(gpus, .vendor == 'nvidia')", true},
		{"${{ sdk.rocm }}", false},
	}
	for _, tc := range tests {
		got, err := EvalBool(tc.src, facts())
		if err != nil || got != tc.want {
			t.Errorf("EvalBool(%q) = %v, %v; want %v", tc.src, got, err, tc.want)
		}
	}
}

func TestInterpolateAndValue(t *testing.T) {
	env := facts()
	tests := []struct {
		name, in, want string
		wantErr        bool
	}{
		{"plain", "hello", "hello", false},
		{"one", "${{ os }}", "linux", false},
		{"embedded", "-j${{ cpu.threads }}!", "-j16!", false},
		{"two", "${{ os }}-${{ arch }}", "linux-amd64", false},
		{"float", "x${{ ratio }}", "x1.5", false},
		{"whole float", "${{ 2.0 }}", "2", false},
		{"bool", "${{ true }}/${{ false }}", "true/false", false},
		{"nil", "a${{ nothing }}b", "ab", false},
		{"brace in string", "${{ '}}' }}", "}}", false},
		{"map literal", "${{ {'a': 1}.a }}", "1", false},
		{"list embedded", "x ${{ gpus }}", "", true},
		{"unterminated", "${{ os", "", true},
		{"unterminated str", "${{ 'abc }}", "", true},
		{"syntax", "${{ 1 + }}", "", true},
		{"empty", "${{ }}", "", true},
		{"join inside", "-D=${{ join(map(gpus, .cuda_arch), ';') }}", "-D=89;86", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Interpolate(tc.in, env)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}

	v, err := Value("  ${{ gpus }}  ", env)
	if err != nil {
		t.Fatal(err)
	}
	if l, ok := v.([]any); !ok || len(l) != 2 {
		t.Fatalf("Value list: %#v", v)
	}
	if v, _ := Value("${{ cpu.threads }}", env); v != 16 {
		t.Fatalf("Value int: %#v", v)
	}
	if v, _ := Value("no template", env); v != "no template" {
		t.Fatalf("Value literal: %#v", v)
	}
	if v, _ := Value("a ${{ os }}", env); v != "a linux" {
		t.Fatalf("Value mixed: %#v", v)
	}
}

func TestValidate(t *testing.T) {
	good := []string{"", "plain", "${{ os == 'linux' }}", "a ${{ x }} b ${{ y.z }}", "${{ any(gpus, .vendor == 'amd') }}"}
	bad := []string{"${{ 1 + }}", "${{ ", "${{ }}", "${{ foo( }}", "${{ " + strings.Repeat("a", MaxExprLen+1) + " }}"}
	for _, s := range good {
		if err := Validate(s); err != nil {
			t.Errorf("Validate(%q): %v", s, err)
		}
	}
	for _, s := range bad {
		if err := Validate(s); err == nil {
			t.Errorf("Validate(%.30q) = nil, want error", s)
		}
	}
	if err := Validate("${{ gpus.any(.vendor == 'x') }}"); err == nil {
		t.Error("method-call style is unsupported and should be a compile error")
	}
}

func TestRuntimeErrorsNotPanics(t *testing.T) {
	for _, src := range []string{"1 / 0 + 'a'", "'a' + 1", "[1,2][10]", "len(5)", "1..100000000"} {
		_, _ = Eval(src, nil) // must not panic
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[any]string{nil: "", 3: "3", int64(4): "4", uint8(5): "5", 1.0: "1", 2.5: "2.5", true: "true", "s": "s"} {
		got, err := Format(in)
		if err != nil || got != want {
			t.Errorf("Format(%v) = %q, %v", in, got, err)
		}
	}
	if _, err := Format(map[string]any{}); err == nil {
		t.Error("map should fail")
	}
}

func TestConcurrentUse(t *testing.T) {
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 100; j++ {
				if _, err := Interpolate("${{ os }}-${{ cpu.threads }}", facts()); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}

func FuzzInterpolate(f *testing.F) {
	for _, s := range []string{"", "plain", "${{ os }}", "${{ ", "}}", "${{ '}}' }}", "a${{1+1}}b${{ tools.x }}",
		"${{ any(gpus, .vendor == 'nvidia') }}", "${{ {'a':{'b':1}} }}", "${{ ${{ }} }}", "${{ \"\\\"\" }}", "${{ 1 ? 2 : 3 }}",
		"${{ join(gpus, ',') }}", "${{ first(x).y.z }}", "${{ version_gte('1','2') }}"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		env := Env{"os": "linux", "gpus": []any{map[string]any{"vendor": "nvidia"}}}
		_ = Validate(s)
		_, _ = Interpolate(s, env)
		_, _ = Value(s, env)
		_, _ = EvalBool(s, env)
	})
}
