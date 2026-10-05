// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"flag"
	"fmt"
	"os"
	"text/template"
)

var (
	importPath = flag.String("importpath", "", "Import path of the package")
	output     = flag.String("out", "", "Output file path")
)

var mainTmpl = template.Must(template.New("main").Parse(`package main

import (
	"fmt"
	"os"

	host "{{.ImportPath}}"
)

func main() {
	if err := host.NewBinary().Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
`))

func main() {
	flag.Parse()
	if *importPath == "" || *output == "" {
		flag.Usage()
		os.Exit(1)
	}

	f, err := os.Create(*output)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create output: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	data := struct {
		ImportPath string
	}{
		ImportPath: *importPath,
	}

	if err := mainTmpl.Execute(f, data); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to execute template: %v\n", err)
		os.Exit(1)
	}
}
