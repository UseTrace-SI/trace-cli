//go:build treesitter

package structure

import (
	"fmt"
	"testing"
)

func TestFunctionChanges(t *testing.T) {
	cases := []struct{ path, before, after string }{
		{"file.go", "package p\nfunc Old() int { return 1 }\nfunc Changed() int { return 1 }\nfunc Gone() { println(9) }\n", "package p\nfunc New() int { return 1 }\nfunc Changed() int { return 2 }\nfunc Added() { println(3) }\n"},
		{"file.ts", "function Old() { return 1; }\nfunction Changed() { return 1; }\nfunction Gone() { return 9; }\n", "function New() { return 1; }\nfunction Changed() { return 2; }\nfunction Added() { return 3; }\n"},
		{"file.py", "def Old():\n    return 1\ndef Changed():\n    return 1\ndef Gone():\n    return 9\n", "def New():\n    return 1\ndef Changed():\n    return 2\ndef Added():\n    return 3\n"},
		{"file.rs", "fn Old() -> i32 { 1 }\nfn Changed() -> i32 { 1 }\nfn Gone() -> i32 { 9 }\n", "fn New() -> i32 { 1 }\nfn Changed() -> i32 { 2 }\nfn Added() -> i32 { 3 }\n"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			changes := Classify(tc.path, tc.before, tc.after)
			found := map[string]bool{}
			for _, ch := range changes {
				found[ch.Kind] = true
				if ch.StartLine < 1 || ch.EndLine < ch.StartLine {
					t.Fatalf("invalid line range: %+v", ch)
				}
			}
			for _, kind := range []string{"function-added", "function-removed", "function-renamed", "function-changed"} {
				if !found[kind] {
					t.Fatalf("missing %s: %+v", kind, changes)
				}
			}
		})
	}
}

func TestUnsupportedFileHasNoChanges(t *testing.T) {
	if got := Classify("notes.md", "old", "new"); len(got) != 0 {
		t.Fatalf("unexpected changes: %v", got)
	}
}

func TestTSXArrowFunctionRename(t *testing.T) {
	changes := Classify("view.tsx", "const Old = () => <div>ok</div>;\n", "const New = () => <div>ok</div>;\n")
	if len(changes) != 1 || changes[0].Kind != "function-renamed" {
		t.Fatalf("TSX change: %+v", changes)
	}
}

func TestQualifiedPythonMethod(t *testing.T) {
	changes := Classify("view.py", "class Widget:\n    def render(self):\n        return 1\n", "class Widget:\n    def render(self):\n        return 2\n")
	if len(changes) != 1 || changes[0].Name != "Widget.render" {
		t.Fatalf("method change: %+v", changes)
	}
}

func TestFunctionsOfTheSameName(t *testing.T) {
	const inits = "package p\nfunc init() { println(%d) }\nfunc init() { println(2) }\n"
	const property = "class W:\n    @property\n    def x(self):\n        return %d\n    @x.setter\n    def x(self, v):\n        self.v = v\n"
	cases := []struct{ name, path, before, after, want string }{
		{"first init changed", "a.go", fmt.Sprintf(inits, 1), fmt.Sprintf(inits, 3), "function-changed init 2"},
		{"getter changed", "a.py", fmt.Sprintf(property, 1), fmt.Sprintf(property, 3), "function-changed W.x 3"},
		{"init added in front", "a.go", "package p\nfunc init() { println(2) }\n", fmt.Sprintf(inits, 1), "function-added init 2"},
		{"init removed", "a.go", fmt.Sprintf(inits, 1), "package p\nfunc init() { println(2) }\n", "function-removed init 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changes := Classify(tc.path, tc.before, tc.after)
			if len(changes) != 1 {
				t.Fatalf("changes: %+v", changes)
			}
			if got := fmt.Sprintf("%s %s %d", changes[0].Kind, changes[0].Name, changes[0].StartLine); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReceiverVariableIsNotPartOfTheName(t *testing.T) {
	for _, tc := range []struct{ before, after, name string }{
		{"func (s *Server) Run() { println(1) }", "func (srv *Server) Run() { println(1) }", "Server.Run"},
		{"func (l List[T]) Len() int { return 1 }", "func (list *List[T]) Len() int { return 1 }", "List.Len"},
	} {
		changes := Classify("a.go", "package p\n"+tc.before+"\n", "package p\n"+tc.after+"\n")
		if len(changes) != 1 || changes[0].Kind != "function-changed" || changes[0].Name != tc.name {
			t.Fatalf("%s: %+v", tc.name, changes)
		}
	}
}

func TestRenamesAreTheSameEveryTime(t *testing.T) {
	before := "class A:\n    def a(self):\n        return 1\nclass B:\n    def b(self):\n        return 1\n"
	after := "class A:\n    def c(self):\n        return 1\nclass B:\n    def d(self):\n        return 1\n"
	for range 50 {
		changes := Classify("a.py", before, after)
		if len(changes) != 2 || changes[0].Name != "A.a → A.c" || changes[1].Name != "B.b → B.d" {
			t.Fatalf("changes: %+v", changes)
		}
	}
}
