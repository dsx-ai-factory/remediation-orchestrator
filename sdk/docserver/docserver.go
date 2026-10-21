// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package docserver

import (
	"embed"
	"html/template"
	"io"
	"net/http"
	"time"

	"github.com/sourcegraph/conc/panics"
	httpSwagger "github.com/swaggo/http-swagger/v2"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/md"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

//go:embed templates/*
var docsFS embed.FS

//go:embed swagger.json
var swaggerFS embed.FS

// DocsRuntimeBuilder resolves the runtime whose modules should be documented for a request.
type DocsRuntimeBuilder func(r *http.Request) (*scriptrt.Runtime, error)

type DocServer struct {
	docsRuntimeBuilder DocsRuntimeBuilder
}

func NewDocServer(docsRuntimeBuilder DocsRuntimeBuilder) *DocServer {
	return &DocServer{docsRuntimeBuilder: docsRuntimeBuilder}
}

func (ds *DocServer) RegisterRoutes(m *authz.AuthorizedMux) {
	// The explorer itself is served under /swagger/explorer/ so that
	// /swagger/index.html stays free for the page that embeds it. The handler
	// keys off the trailing file name, not the directory, so the "explorer"
	// segment only has to be distinct -- api_docs.html must use the same path.
	m.HandlePublic("GET /swagger/", httpSwagger.Handler(
		httpSwagger.URL("/swagger/doc.json"),
		httpSwagger.Layout(httpSwagger.BaseLayout),
	))
	m.HandlePublicFunc("GET /swagger/{$}", ds.serveAPIDocs)
	m.HandlePublicFunc("GET /swagger/index.html", ds.serveAPIDocs)
	m.HandlePublicFunc("GET /swagger/doc.json", ds.serveSwagger)

	m.HandlePublicFunc("GET /docs", ds.serveDocs)
	m.HandlePublicFunc("GET /api/v1/docs/starlark", ds.serveStarlarkDocsJSON)
}

func (ds *DocServer) serveAPIDocs(w http.ResponseWriter, r *http.Request) {
	htmlutil.RenderTemplate(r.Context(), docsFS, "templates/api_docs.html", w, htmlutil.MapPage{
		"Title":             "API Docs",
		"ContentLayoutType": "None",
	})
}

func (ds *DocServer) serveDocs(w http.ResponseWriter, r *http.Request) {
	rt, err := ds.docsRuntimeBuilder(r)
	if err != nil {
		http.Error(w, "failed to generate module docs: "+err.Error(), http.StatusInternalServerError)
		return
	}

	var navHTML, contentMarkdown string

	rec := panics.Try(func() {
		// Generate nav HTML directly from module structure
		navHTML, err = scriptrt.GenerateModuleDocs(rt, scriptrt.NavHTMLGenerator())
		if err != nil {
			http.Error(w, "failed to generate nav: "+err.Error(), http.StatusInternalServerError)
			return
		}

		// Generate content as markdown
		contentMarkdown, err = scriptrt.GenerateModuleDocs(rt, scriptrt.MarkdownDocGenerator())
		if err != nil {
			http.Error(w, "failed to generate module docs: "+err.Error(), http.StatusInternalServerError)
			return
		}
	})
	if rec.AsError() != nil {
		http.Error(w, "failed to generate module docs: "+rec.AsError().Error(), http.StatusInternalServerError)
		return
	}

	// Convert content markdown to HTML
	contentHTML, err := md.ConvertToHTML(contentMarkdown)
	if err != nil {
		http.Error(w, "failed to generate HTML: "+err.Error(), http.StatusInternalServerError)
		return
	}

	htmlutil.RenderTemplate(r.Context(), docsFS, "templates/docs.html", w, htmlutil.MapPage{
		"Title":             "Remediation Orchestrator Module Docs",
		"ContentLayoutType": "None",
		"NavHTML":           template.HTML(navHTML),
		"DocsHTML":          template.HTML(contentHTML),
	})
}

func (ds *DocServer) serveStarlarkDocsJSON(w http.ResponseWriter, r *http.Request) {
	rt, err := ds.docsRuntimeBuilder(r)
	if err != nil {
		http.Error(w, "failed to generate starlark docs: "+err.Error(), http.StatusInternalServerError)
		return
	}

	var docs string

	rec := panics.Try(func() {
		gen := scriptrt.JSONDocWithLocationGenerator()
		docs, err = scriptrt.GenerateModuleDocs(rt, gen)
	})
	if rec.AsError() != nil {
		http.Error(w, "failed to generate starlark docs: "+rec.AsError().Error(), http.StatusInternalServerError)
		return
	}
	if err != nil {
		http.Error(w, "failed to generate starlark docs: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(docs))
}

func (ds *DocServer) serveSwagger(w http.ResponseWriter, r *http.Request) {
	const fileName = "swagger.json"
	file, err := swaggerFS.Open(fileName)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	http.ServeContent(w, r, fileName, time.Now(), file.(io.ReadSeeker))
}
