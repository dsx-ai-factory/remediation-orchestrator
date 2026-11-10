// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Run audits the tree and writes its list, or with --check reports a stale
// list and writes nothing. It returns 0 when the tree is clean, 1 on a finding
// or a stale list, and 2 on a usage, read or parse error.
func Run(tree Tree, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("moduleaudit", flag.ContinueOnError)
	flags.SetOutput(stderr)
	root := flags.String("root", "", "workspace root, which defaults to BUILD_WORKSPACE_DIRECTORY under bazel run")
	check := flags.Bool("check", false, "report a stale list instead of writing it")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *root == "" {
		*root = os.Getenv("BUILD_WORKSPACE_DIRECTORY")
	}
	if *root == "" {
		fmt.Fprintln(stderr, "moduleaudit: --root is required when not invoked via bazel run")
		return 2
	}
	out, err := tree.audit(os.DirFS(*root))
	if err != nil {
		fmt.Fprintln(stderr, "moduleaudit:", err)
		return 2
	}
	findings := out.findings
	if !*check && out.stale {
		if err := writeList(filepath.Join(*root, filepath.FromSlash(tree.List)), out.list); err != nil {
			fmt.Fprintln(stderr, "moduleaudit:", err)
			return 2
		}
		fmt.Fprintf(stdout, "moduleaudit: wrote %s\n", tree.List)
		findings = slices.DeleteFunc(slices.Clone(findings), func(f finding) bool { return f.pos == tree.List })
	}
	for _, f := range findings {
		fmt.Fprintln(stdout, f)
	}
	fmt.Fprintf(stdout, "moduleaudit: %d registering packages\n", len(out.packages))
	if len(findings) > 0 {
		return 1
	}
	return 0
}

func writeList(p string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, content, 0o644)
}
