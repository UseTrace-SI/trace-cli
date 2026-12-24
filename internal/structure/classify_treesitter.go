//go:build treesitter

package structure

import (
	"path/filepath"
	"sort"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	goGrammar "github.com/tree-sitter/tree-sitter-go/bindings/go"
	pythonGrammar "github.com/tree-sitter/tree-sitter-python/bindings/go"
	rustGrammar "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	typescriptGrammar "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

type symbol struct {
	name, text, body string
	start, end       int
}

// scope returns the class, type or function that contains the symbol.
func (s symbol) scope() string {
	return s.name[:strings.LastIndex(s.name, ".")+1]
}

func languageFor(path string) *sitter.Language {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return sitter.NewLanguage(goGrammar.Language())
	case ".ts":
		return sitter.NewLanguage(typescriptGrammar.LanguageTypescript())
	case ".tsx":
		return sitter.NewLanguage(typescriptGrammar.LanguageTSX())
	case ".py":
		return sitter.NewLanguage(pythonGrammar.Language())
	case ".rs":
		return sitter.NewLanguage(rustGrammar.Language())
	default:
		return nil
	}
}

// receiverType returns the type of a Go method's receiver without its variable
// name, pointer and type parameters, so that renaming the variable does not
// look like another method.
func receiverType(receiver *sitter.Node, data []byte) string {
	for i := uint(0); i < receiver.NamedChildCount(); i++ {
		node := receiver.NamedChild(i)
		if node.Kind() != "parameter_declaration" {
			continue
		}
		node = node.ChildByFieldName("type")
		for node != nil {
			switch node.Kind() {
			case "pointer_type", "parenthesized_type":
				node = node.NamedChild(0)
			case "generic_type":
				node = node.ChildByFieldName("type")
			default:
				return node.Utf8Text(data)
			}
		}
	}
	return ""
}

// symbols returns the functions of a file in source order. A name can occur
// more than once: Go allows several init functions, and a Python property has
// a getter and a setter of the same name.
func symbols(lang *sitter.Language, source string) []symbol {
	data := []byte(source)
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(lang); err != nil {
		return nil
	}
	tree := parser.Parse(data, nil)
	if tree == nil {
		return nil
	}
	defer tree.Close()
	var result []symbol
	var walk func(*sitter.Node, string)
	walk = func(node *sitter.Node, scope string) {
		if node == nil {
			return
		}
		kind := node.Kind()
		if kind == "class_definition" || kind == "class_declaration" || kind == "impl_item" {
			name := node.ChildByFieldName("name")
			if kind == "impl_item" {
				name = node.ChildByFieldName("type")
			}
			if name != nil {
				scope += name.Utf8Text(data) + "."
			}
		}
		function := kind == "function_declaration" || kind == "method_declaration" || kind == "method_definition" || kind == "function_definition" || kind == "function_item"
		if kind == "variable_declarator" {
			value := node.ChildByFieldName("value")
			function = value != nil && (value.Kind() == "arrow_function" || value.Kind() == "function_expression")
		}
		if function {
			nameNode := node.ChildByFieldName("name")
			if nameNode != nil {
				name := scope + nameNode.Utf8Text(data)
				if kind == "method_declaration" {
					if receiver := node.ChildByFieldName("receiver"); receiver != nil {
						if typeName := receiverType(receiver, data); typeName != "" {
							name = typeName + "." + name
						}
					}
				}
				body := node.ChildByFieldName("body")
				if kind == "variable_declarator" {
					body = node.ChildByFieldName("value")
				}
				bodyText := ""
				if body != nil {
					bodyText = body.Utf8Text(data)
				}
				result = append(result, symbol{name: name, text: node.Utf8Text(data), body: strings.TrimSpace(bodyText), start: int(node.StartPosition().Row) + 1, end: int(node.EndPosition().Row) + 1})
				scope = name + "."
			}
		}
		for i := uint(0); i < node.NamedChildCount(); i++ {
			walk(node.NamedChild(i), scope)
		}
	}
	walk(tree.RootNode(), "")
	return result
}

// Classify compares function syntax trees for supported languages. The default
// build omits this parser and its cgo dependencies.
func Classify(path, before, after string) []Change {
	lang := languageFor(path)
	if lang == nil {
		return nil
	}
	old, current := symbols(lang, before), symbols(lang, after)
	oldDone, newDone := make([]bool, len(old)), make([]bool, len(current))
	var changes []Change
	// match pairs every remaining old function with the first remaining new one
	// that same accepts. Both lists are in source order, so the result is too.
	match := func(same func(a, b symbol) bool, found func(a, b symbol)) {
		for i, a := range old {
			for j, b := range current {
				if !oldDone[i] && !newDone[j] && same(a, b) {
					oldDone[i], newDone[j] = true, true
					found(a, b)
				}
			}
		}
	}
	// Unchanged functions go first, so that adding a second function of the
	// same name does not make the first one look changed.
	match(func(a, b symbol) bool { return a.name == b.name && a.text == b.text }, func(a, b symbol) {})
	match(func(a, b symbol) bool { return a.name == b.name }, func(a, b symbol) {
		changes = append(changes, Change{Kind: "function-changed", Name: b.name, StartLine: b.start, EndLine: b.end})
	})
	renamed := func(a, b symbol) {
		changes = append(changes, Change{Kind: "function-renamed", Name: a.name + " → " + b.name, StartLine: b.start, EndLine: b.end})
	}
	// A function with the same body in the same class or type is the likelier
	// new name than one elsewhere in the file.
	match(func(a, b symbol) bool { return a.body != "" && a.body == b.body && a.scope() == b.scope() }, renamed)
	match(func(a, b symbol) bool { return a.body != "" && a.body == b.body }, renamed)
	for j, b := range current {
		if !newDone[j] {
			changes = append(changes, Change{Kind: "function-added", Name: b.name, StartLine: b.start, EndLine: b.end})
		}
	}
	for i, a := range old {
		if !oldDone[i] {
			changes = append(changes, Change{Kind: "function-removed", Name: a.name, StartLine: a.start, EndLine: a.end})
		}
	}
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].StartLine == changes[j].StartLine {
			return changes[i].Name < changes[j].Name
		}
		return changes[i].StartLine < changes[j].StartLine
	})
	return changes
}
