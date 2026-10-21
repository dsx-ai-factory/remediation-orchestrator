// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package highlight

import (
	"bytes"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"

	_ "embed"
)

//go:embed themes/nv-dark.xml
var nvDark []byte

//go:embed themes/nv-light.xml
var nvLight []byte

func StarlarkToHTML(source string) (string, error) {
	var b bytes.Buffer

	l := lexers.Get("python")
	if l == nil {
		l = lexers.Analyse(source)
	}
	if l == nil {
		l = lexers.Fallback
	}
	l = chroma.Coalesce(l)

	// Determine formatter.
	formatter := html.New(html.WithLineNumbers(true))
	s, err := chroma.NewXMLStyle(bytes.NewReader(nvDark))
	if err != nil {
		s = styles.Get("monokai")
		if s == nil {
			s = styles.Fallback
		}
	}

	it, err := l.Tokenise(nil, source)
	if err != nil {
		return "", err
	}

	err = formatter.Format(&b, s, it)
	if err != nil {
		return "", err
	}

	return b.String(), nil
}

func TermToHTML(source string) (string, error) {
	var b bytes.Buffer

	l := lexers.Get("bash_session")
	l = chroma.Coalesce(l)

	// Determine formatter.
	formatter := html.New(html.WithLineNumbers(true))
	s, err := chroma.NewXMLStyle(bytes.NewReader(nvDark))
	if err != nil {
		s = styles.Get("monokai")
		if s == nil {
			s = styles.Fallback
		}
	}

	it, err := l.Tokenise(nil, source)
	if err != nil {
		return "", err
	}

	err = formatter.Format(&b, s, it)
	if err != nil {
		return "", err
	}

	return b.String(), nil
}
