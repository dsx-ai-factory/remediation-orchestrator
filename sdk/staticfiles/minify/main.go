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
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tdewolff/minify/v2"
	"github.com/tdewolff/minify/v2/css"
	"github.com/tdewolff/minify/v2/html"
	"github.com/tdewolff/minify/v2/js"
	"github.com/tdewolff/minify/v2/json"
	"github.com/tdewolff/minify/v2/svg"
	"github.com/tdewolff/minify/v2/xml"
)

func main() {
	var (
		input  = flag.String("input", "", "Input file path")
		output = flag.String("output", "", "Output file path")
		mtype  = flag.String("type", "", "Media type (css, js, html, json, svg, xml) - if empty, detected from file extension")
	)
	flag.Parse()

	if *input == "" || *output == "" {
		fmt.Fprintf(os.Stderr, "Usage: %s -input <file> -output <file> [-type <type>]\n", os.Args[0])
		os.Exit(1)
	}

	// Initialize minifier
	m := minify.New()
	m.AddFunc("text/css", css.Minify)
	m.AddFunc("text/html", html.Minify)
	m.AddFunc("application/javascript", js.Minify)
	m.AddFunc("text/javascript", js.Minify)
	m.AddFunc("application/json", json.Minify)
	m.AddFunc("image/svg+xml", svg.Minify)
	m.AddFunc("application/xml", xml.Minify)
	m.AddFunc("text/xml", xml.Minify)

	// Determine media type
	mediaType := detectMediaType(*input, *mtype)
	if mediaType == "" {
		fmt.Fprintf(os.Stderr, "Error: Could not determine media type for %s\n", *input)
		os.Exit(1)
	}

	// Read input file
	inputData, err := os.ReadFile(*input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading input file: %v\n", err)
		os.Exit(1)
	}

	// Minify
	minified, err := m.Bytes(mediaType, inputData)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error minifying: %v\n", err)
		os.Exit(1)
	}

	// Create output directory if needed
	outputDir := filepath.Dir(*output)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating output directory: %v\n", err)
		os.Exit(1)
	}

	// Write output file
	if err := os.WriteFile(*output, minified, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing output file: %v\n", err)
		os.Exit(1)
	}

	// Print statistics
	originalSize := len(inputData)
	minifiedSize := len(minified)
	reduction := float64(originalSize-minifiedSize) / float64(originalSize) * 100
	fmt.Printf("Minified %s: %d → %d bytes (%.1f%% reduction)\n",
		*input, originalSize, minifiedSize, reduction)
}

func detectMediaType(filename, typeFlag string) string {
	// If type is explicitly provided, use it
	if typeFlag != "" {
		switch strings.ToLower(typeFlag) {
		case "css":
			return "text/css"
		case "js", "javascript":
			return "application/javascript"
		case "html":
			return "text/html"
		case "json":
			return "application/json"
		case "svg":
			return "image/svg+xml"
		case "xml":
			return "application/xml"
		}
	}

	// Otherwise detect from file extension
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".css":
		return "text/css"
	case ".js", ".mjs":
		return "application/javascript"
	case ".html", ".htm":
		return "text/html"
	case ".json":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	case ".xml":
		return "application/xml"
	default:
		return ""
	}
}

// CopyFile copies a file from src to dst
func copyFile(src, dst string) error {
	// Open source file
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	// Create destination directory if needed
	dstDir := filepath.Dir(dst)
	if err = os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}

	// Create destination file
	dstFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	// Copy the content
	_, err = io.Copy(dstFile, srcFile)
	return err
}
