// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rocs

import "sync"

type RendererRegistry struct {
	mu        sync.RWMutex
	renderers map[ActionKind]RendererFunc
	fallbacks []RendererFunc
}

func NewRendererRegistry() *RendererRegistry {
	return &RendererRegistry{
		renderers: make(map[ActionKind]RendererFunc),
	}
}

func (r *RendererRegistry) Register(kind ActionKind, renderer RendererFunc) {
	if r == nil || kind == "" || renderer == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.renderers[kind] = renderer
}

func (r *RendererRegistry) RegisterFallback(renderer RendererFunc) {
	if r == nil || renderer == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fallbacks = append(r.fallbacks, renderer)
}

func (r *RendererRegistry) Render(ctx RenderContext) (CommandResponse, bool, error) {
	if r == nil {
		return CommandResponse{}, false, nil
	}
	r.mu.RLock()
	renderer := r.renderers[ctx.Event.Kind]
	r.mu.RUnlock()
	if renderer == nil {
		return CommandResponse{}, false, nil
	}
	return renderer(ctx)
}

func (r *RendererRegistry) RenderFallback(ctx RenderContext) (CommandResponse, bool, error) {
	if r == nil {
		return CommandResponse{}, false, nil
	}
	r.mu.RLock()
	fallbacks := append([]RendererFunc(nil), r.fallbacks...)
	r.mu.RUnlock()
	for _, renderer := range fallbacks {
		response, handled, err := renderer(ctx)
		if handled || err != nil {
			return response, handled, err
		}
	}
	return CommandResponse{}, false, nil
}
