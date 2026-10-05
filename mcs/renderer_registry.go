// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcs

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
