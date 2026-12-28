// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// setupREPLTest is a helper to initialize a REPLSession for testing.
func setupREPLTest(t *testing.T) *REPLSession {
	rt := NewRuntime(slog.Default()) // Use a default logger for tests.
	rt.LoadModules(&Modules{})       // make sure modules are loaded
	repl := NewREPLSession(rt, nil)
	if err := repl.initialize(); err != nil {
		t.Fatalf("failed to initialize REPL session: %v", err)
	}
	return repl
}

func TestREPLSession_Execute(t *testing.T) {
	tests := []struct {
		name        string
		code        string
		wantOutput  string
		wantResult  starlark.Value
		expectedErr string
	}{
		{
			name:       "simple expression",
			code:       "1 + 1",
			wantOutput: "2",
			wantResult: starlark.MakeInt(2),
		},
		{
			name:       "print statement",
			code:       "print('hello')",
			wantOutput: "hello\n",
			wantResult: starlark.None,
		},
		{
			name:        "syntax error",
			code:        "1 +",
			expectedErr: "error parsing code",
		},
		{
			name:        "evaluation error",
			code:        "1 / 0",
			expectedErr: "error evaluating code",
		},
		{
			name: "multiple statements",
			code: `
x = 10
y = 20
print(x + y)
`,
			wantOutput: "30\n",
			wantResult: starlark.None, // Last statement is print, so result is None
		},
		{
			name:       "print with kwargs",
			code:       "print(1,2,3,a=4,b=5)",
			wantOutput: "1 2 3 \"a\"=4 \"b\"=5\n",
			wantResult: starlark.None,
		},
		{
			name:       "print no args",
			code:       "print()",
			wantOutput: "\n",
			wantResult: starlark.None,
		},
		{
			name:       "assignment",
			code:       "x = 1",
			wantOutput: "",
			wantResult: starlark.None,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repl := setupREPLTest(t)
			gotResult, gotOutput, err := repl.Execute(tt.code)

			if tt.expectedErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.expectedErr)
				}
				if !strings.Contains(err.Error(), tt.expectedErr) {
					t.Fatalf("expected error containing %q, got %q", tt.expectedErr, err)
				}
				return // Stop here if we expected an error
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if gotOutput != tt.wantOutput {
				t.Errorf("Execute() gotOutput = %q, want %q", gotOutput, tt.wantOutput)
			}

			if tt.wantResult == nil {
				return
			}

			if gotResult == nil {
				return
			}

			if gotResult.String() != tt.wantResult.String() {
				t.Errorf("Execute() gotResult = %v, want %v", gotResult, tt.wantResult)
			}
		})
	}
}

func TestREPLSession_GetCompletions(t *testing.T) {
	repl := setupREPLTest(t)

	completions, err := repl.GetCompletions()
	if err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}

	if completions == "" {
		t.Error("GetCompletions() returned empty string")
	}

	// Should be valid JSON
	if !strings.HasPrefix(completions, "[") || !strings.HasSuffix(completions, "]") {
		t.Errorf("GetCompletions() should return JSON array, got: %s", completions[:min(100, len(completions))])
	}
}

func TestREPLSession_GetCompletions_IncludesHelp(t *testing.T) {
	repl := setupREPLTest(t)

	completions, err := repl.GetCompletions()
	if err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}

	if !strings.Contains(completions, `"name": "help"`) {
		t.Error("GetCompletions() should include help function in completions")
	}
}

func TestREPLSession_GetCompletions_OmitsModuleMembers(t *testing.T) {
	repl := setupREPLTest(t)

	completions, err := repl.GetCompletions()
	if err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}

	var docs []StarModuleDoc
	if err = json.Unmarshal([]byte(completions), &docs); err != nil {
		t.Fatalf("GetCompletions() returned invalid JSON: %v", err)
	}

	var moduleName string
	for _, doc := range docs {
		if doc.Name == "" {
			if len(doc.Functions) == 0 {
				t.Error("builtins should keep their functions in the index")
			}
			continue
		}
		if len(doc.Functions) != 0 || len(doc.Types) != 0 || len(doc.Constants) != 0 {
			t.Errorf("module %q should not carry members in the index", doc.Name)
		}
		moduleName = doc.Name
	}
	if moduleName == "" {
		t.Skip("test runtime has no named modules")
	}

	moduleDoc, err := repl.GetModuleCompletions(moduleName, 0)
	if err != nil {
		t.Fatalf("GetModuleCompletions(%q) failed: %v", moduleName, err)
	}
	var doc StarModuleDoc
	if err = json.Unmarshal([]byte(moduleDoc), &doc); err != nil {
		t.Fatalf("GetModuleCompletions() returned invalid JSON: %v", err)
	}
	if doc.Name != moduleName {
		t.Errorf("got module %q, want %q", doc.Name, moduleName)
	}

	if _, err := repl.GetModuleCompletions("no_such_module", 0); err == nil {
		t.Error("GetModuleCompletions() should fail for an unknown module")
	}
}

func TestJSONModuleDocPageGenerator_PagesCoverModule(t *testing.T) {
	repl := setupREPLTest(t)
	if _, err := repl.GetCompletions(); err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}
	modules := repl.rt.StarModules()

	readPage := func(moduleName string, cursor, maxBytes int) StarModuleDocPage {
		t.Helper()
		raw, err := JSONModuleDocPageGenerator(moduleName, cursor, maxBytes)(repl.rt, modules)
		if err != nil {
			t.Fatalf("page for %q at cursor %d failed: %v", moduleName, cursor, err)
		}
		var page StarModuleDocPage
		if err = json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatalf("invalid page JSON: %v", err)
		}
		return page
	}

	checked := 0
	for name := range modules {
		whole := readPage(name, 0, 1<<30)
		if whole.NextCursor != nil {
			t.Fatalf("module %q: unbounded page should not have a next cursor", name)
		}
		want := len(whole.Constants) + len(whole.Functions) + len(whole.Types)
		if want < 2 {
			continue
		}

		// A one-byte budget forces a single item per page.
		got, cursor := 0, 0
		for pages := 0; ; pages++ {
			if pages > want {
				t.Fatalf("module %q: paging did not terminate", name)
			}
			page := readPage(name, cursor, 1)
			got += len(page.Constants) + len(page.Functions) + len(page.Types)
			if page.NextCursor == nil {
				break
			}
			cursor = *page.NextCursor
		}
		if got != want {
			t.Errorf("module %q: pages returned %d items, want %d", name, got, want)
		}
		checked++
	}
	if checked == 0 {
		t.Skip("test runtime has no module with multiple items")
	}

	if _, err := JSONModuleDocPageGenerator("", 1<<20, 1)(repl.rt, modules); err == nil {
		t.Error("expected an out-of-range cursor to fail")
	}
}

func TestREPLSession_GetCompletions_IncludesTypedModule(t *testing.T) {
	repl := setupREPLTest(t)
	raw, err := repl.GetCompletions()
	if err != nil {
		t.Fatal(err)
	}
	var index []StarModuleDoc
	if err = json.Unmarshal([]byte(raw), &index); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, module := range index {
		if module.Name != "typed" {
			continue
		}
		found = true
		if len(module.Functions) != 0 || len(module.Constants) != 0 || len(module.Types) != 0 {
			t.Fatal("typed index entry contains members instead of using module paging")
		}
	}
	if !found {
		t.Fatal("typed module missing from empty-module runtime index")
	}
	raw, err = repl.GetModuleCompletions("typed", 0)
	if err != nil {
		t.Fatal(err)
	}
	var page StarModuleDocPage
	if err = json.Unmarshal([]byte(raw), &page); err != nil {
		t.Fatal(err)
	}
	if page.Name != "typed" || page.NextCursor != nil || len(page.Functions) != 4 || len(page.Constants) != 5 {
		t.Fatalf("incomplete typed page: %+v", page)
	}
	var names []string
	for _, fn := range page.Functions {
		names = append(names, fn.Name)
	}
	for _, constant := range page.Constants {
		names = append(names, constant.Name)
	}
	slices.Sort(names)
	want := []string{"any", "bool", "dict", "float", "int", "list", "optional", "str", "struct"}
	if !slices.Equal(names, want) {
		t.Fatalf("typed page members = %v, want %v", names, want)
	}
}

func TestTypedBuiltinInRuntimeWithEmptyModules(t *testing.T) {
	rt := NewRuntime(slog.Default())
	rt.LoadModules(NewModules())
	session, err := rt.LoadScript(&Script{Name: "typed.star", Contents: `
Person = typed.struct(name = typed.str)
person = Person(name = "Ada")
answer = person.name
`})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := session.GetGlobal("answer")
	if err != nil || answer != starlark.String("Ada") {
		t.Fatalf("typed runtime answer = %v, %v", answer, err)
	}
}

func TestREPLSession_GetSessionVariables_IncludesTypedStructAttributes(t *testing.T) {
	repl := setupREPLTest(t)

	_, _, err := repl.Execute(`
Email = typed.struct(
	local = typed.str,
	domain = typed.str,
)
Person = typed.struct(
	name = typed.str,
	age = typed.int,
	email = Email,
	nickname = typed.optional(typed.str),
	backup_email = typed.optional(Email),
)
person = Person(
	name = "Ada",
	age = 42,
	email = Email(local = "ada", domain = "example.com"),
)
`)
	if err != nil {
		t.Fatalf("Failed to execute code: %v", err)
	}

	variablesJSON, err := repl.GetSessionVariables()
	if err != nil {
		t.Fatalf("GetSessionVariables() failed: %v", err)
	}

	var variables map[string]struct {
		Type       string `json:"type"`
		Value      string `json:"value"`
		Attributes []struct {
			Name       string `json:"name"`
			Type       string `json:"type"`
			Attributes []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"attributes"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal([]byte(variablesJSON), &variables); err != nil {
		t.Fatalf("failed to unmarshal variables JSON: %v", err)
	}

	person, ok := variables["person"]
	if !ok {
		t.Fatalf("variables missing person: %s", variablesJSON)
	}
	if person.Type != "typed.struct" {
		t.Fatalf("person type = %q, want typed.struct", person.Type)
	}

	attrTypes := make(map[string]string)
	var attrNames []string
	for _, attr := range person.Attributes {
		attrTypes[attr.Name] = attr.Type
		attrNames = append(attrNames, attr.Name)
	}
	if !slices.IsSorted(attrNames) {
		t.Errorf("attributes are not sorted: %v", attrNames)
	}
	wantAttrs := map[string]string{
		"age":          "typed.int",
		"backup_email": "typed.optional(typed.struct(...))",
		"email":        "typed.struct(...)",
		"name":         "typed.str",
		"nickname":     "typed.optional(typed.str)",
	}
	for name, wantType := range wantAttrs {
		if got := attrTypes[name]; got != wantType {
			t.Errorf("person attribute %s type = %q, want %q", name, got, wantType)
		}
	}

	nestedAttrTypes := make(map[string]map[string]string)
	for _, attr := range person.Attributes {
		nestedAttrTypes[attr.Name] = make(map[string]string)
		for _, nestedAttr := range attr.Attributes {
			nestedAttrTypes[attr.Name][nestedAttr.Name] = nestedAttr.Type
		}
	}
	for _, attrName := range []string{"email", "backup_email"} {
		if got := nestedAttrTypes[attrName]["domain"]; got != "typed.str" {
			t.Errorf("person.%s.domain type = %q, want typed.str", attrName, got)
		}
	}
}

func TestREPLSession_GetSessionVariables_Empty(t *testing.T) {
	repl := setupREPLTest(t)

	variables, err := repl.GetSessionVariables()
	if err != nil {
		t.Fatalf("GetSessionVariables() failed: %v", err)
	}

	if variables != "{}" {
		t.Errorf("GetSessionVariables() should return empty object for new session, got: %s", variables)
	}
}

func TestREPLSession_GetSessionVariables_WithUserVariables(t *testing.T) {
	repl := setupREPLTest(t)

	// Execute some code to create user variables
	_, _, err := repl.Execute("foo = 'bar'")
	if err != nil {
		t.Fatalf("Failed to execute code: %v", err)
	}

	_, _, err = repl.Execute("num = 42")
	if err != nil {
		t.Fatalf("Failed to execute code: %v", err)
	}

	variables, err := repl.GetSessionVariables()
	if err != nil {
		t.Fatalf("GetSessionVariables() failed: %v", err)
	}

	var values map[string]map[string]any
	if err := json.Unmarshal([]byte(variables), &values); err != nil {
		t.Fatal(err)
	}
	for name, info := range values {
		if _, ok := info["attributes"]; ok {
			t.Errorf("ordinary variable %s unexpectedly has attributes", name)
		}
	}

	// Should contain our user variables
	if !strings.Contains(variables, "foo") {
		t.Errorf("GetSessionVariables() should contain 'foo', got: %s", variables)
	}

	if !strings.Contains(variables, "num") {
		t.Errorf("GetSessionVariables() should contain 'num', got: %s", variables)
	}

	// Should not contain built-ins like 'print'
	if strings.Contains(variables, "print") {
		t.Errorf("GetSessionVariables() should not contain built-ins like 'print', got: %s", variables)
	}
}

func TestREPLSession_GetSessionVariables_FilterBuiltins(t *testing.T) {
	repl := setupREPLTest(t)

	// Execute code that uses built-ins but doesn't create new ones
	_, _, err := repl.Execute("print('hello')")
	if err != nil {
		t.Fatalf("Failed to execute code: %v", err)
	}

	variables, err := repl.GetSessionVariables()
	if err != nil {
		t.Fatalf("GetSessionVariables() failed: %v", err)
	}

	// Should still be empty since we didn't create user variables
	if variables != "{}" {
		t.Errorf("GetSessionVariables() should return empty object when only using built-ins, got: %s", variables)
	}
}
