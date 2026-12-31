// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

type helpObject struct{}

func (*helpObject) Decode(_ workflow.Context, value string) (string, error) {
	return value + "!", nil
}

func (obj *helpObject) Attrs() StarDict {
	return StarDict{"decode": MakeStarFn("Decode an object value.", []Param{{Name: "value", Doc: "Input."}}, []Return{{Name: "out", Doc: "Output."}}, obj.Decode)}
}

func TestTryFn_REPLAndHelp(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		obj := &helpObject{}
		rt := NewRuntimeWithModules(slogt.New(t), NewModules(WithModule("example", ModuleFunc("API.", func(*Session, *slog.Logger) StarDict {
			return StarDict{
				"decode": MakeStarFn("Decode a test value.", []Param{{Name: "value", Doc: "Input."}}, []Return{{Name: "out", Doc: "Output."}}, obj.Decode),
				"object": MakeStarValue("An object.", obj),
			}
		}, MakeStarType("An object.", obj)))))
		repl := NewREPLSession(rt, nil, WithTemporalThreadModifier(ctx))
		for _, tc := range []struct{ expression, want string }{
			{`example.decode("ok")`, `"ok!"`},
			{`try_fn(example.decode, "ok")`, `Ok("ok!")`},
			{`try_fn(example.object.decode, "ok")`, `Ok("ok!")`},
			{`try_fn(json.decode, "{}")`, `Ok({})`},
		} {
			value, _, err := repl.Execute(tc.expression)
			if err != nil || value.String() != tc.want {
				return fmt.Errorf("REPL %s = %v, %v, want %s", tc.expression, value, err, tc.want)
			}
		}
		for _, tc := range []struct{ expression, want string }{
			{"help(example.decode)", "Decode a test value."},
			{"help(example.object.decode)", "Decode an object value."},
			{"help(try_fn)", `Example: try_fn(stringutils.base64_decode, "YQ==") -> Ok("a")`},
		} {
			_, text, err := repl.Execute(tc.expression)
			if err != nil || !strings.Contains(text, tc.want) {
				return fmt.Errorf("%s = %q, %v, want %q", tc.expression, text, err, tc.want)
			}
		}
		if _, _, err := repl.Execute("def helper():\n    return 1"); err != nil {
			return err
		}
		for _, tc := range []struct{ expression, want string }{
			{`try_fn(json.decode, "{")`, "json.decode"},
			{`try_fn(helper)`, "expected a builtin"},
			{`try_fn(1)`, "expected a builtin"},
			{`try_fn(example.decode, "ok", maestro={"use_result": True})`, "maestro cannot be supplied"},
		} {
			_, _, err := repl.Execute(tc.expression)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				return fmt.Errorf("%s error = %v, want %q", tc.expression, err, tc.want)
			}
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
