// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"context"
	"fmt"
	"strings"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
)

func (a *activities) resolveProject(ctx context.Context, client *client, cfg ModuleConfig, selector string) (string, error) {
	if selector == "" {
		selector = cfg.WithDefaults().DefaultProject
	}
	if projectIDPattern.MatchString(selector) {
		return selector, nil
	}
	if firebirdIDPattern.MatchString(selector) {
		return "", fmt.Errorf("expected a Firebird project ID or name, got %q", selector)
	}
	seen := map[string]struct{}{}
	for token := ""; ; {
		callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
		response, err := client.projects.ListProjects(callCtx, &v1.ListProjectsRequest{
			PageSize:  pageSize,
			PageToken: token,
		})
		cancel()
		if err != nil {
			return "", fmt.Errorf("resolve Firebird project %q: %w", selector, err)
		}
		for _, project := range response.GetProjects() {
			if strings.EqualFold(project.GetName(), selector) {
				return project.GetId(), nil
			}
		}
		next := response.GetNextPageToken()
		if next == "" {
			return "", fmt.Errorf("Firebird project %q was not found", selector)
		}
		if _, repeated := seen[next]; repeated {
			return "", fmt.Errorf("resolve Firebird project %q: repeated page token", selector)
		}
		seen[next] = struct{}{}
		token = next
	}
}

func (a *activities) resolveBM(ctx context.Context, client *client, cfg ModuleConfig, project, selector string) (string, string, error) {
	if bmIDPattern.MatchString(selector) {
		if project == "" {
			items, err := a.listTenantBMProtos(ctx, client)
			if err != nil {
				return "", "", err
			}
			for _, bm := range items {
				if bm.GetId() != selector {
					continue
				}
				if bm.GetProjectId() == "" {
					return "", "", fmt.Errorf("Firebird BM %q has no project ID", selector)
				}
				return bm.GetProjectId(), selector, nil
			}
			return "", "", fmt.Errorf("Firebird BM %q was not found in tenant", selector)
		}
		projectID, err := a.resolveProject(ctx, client, cfg, project)
		if err != nil {
			return "", "", err
		}
		return projectID, selector, nil
	}
	if firebirdIDPattern.MatchString(selector) {
		return "", "", fmt.Errorf("expected a Firebird BM ID or name, got %q", selector)
	}
	projectID, err := a.resolveProject(ctx, client, cfg, project)
	if err != nil {
		return "", "", err
	}
	items, err := a.listProjectBMs(ctx, client, projectID)
	if err != nil {
		return "", "", err
	}
	for _, bm := range items {
		if strings.EqualFold(bm.GetName(), selector) {
			return projectID, bm.GetId(), nil
		}
	}
	return "", "", fmt.Errorf("Firebird BM %q was not found in project %q", selector, projectID)
}

func (a *activities) listTenantBMProtos(ctx context.Context, client *client) ([]*v1.BM, error) {
	var items []*v1.BM
	seen := map[string]struct{}{}
	for token := ""; ; {
		callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
		response, err := client.bms.ListTenantBMs(callCtx, &v1.ListTenantBMsRequest{
			PageSize:  pageSize,
			PageToken: token,
		})
		cancel()
		if err != nil {
			return nil, fmt.Errorf("list tenant Firebird BMs: %w", err)
		}
		items = append(items, response.GetItems()...)
		next := response.GetNextPageToken()
		if next == "" {
			return items, nil
		}
		if _, repeated := seen[next]; repeated {
			return nil, fmt.Errorf("list tenant Firebird BMs: repeated page token")
		}
		seen[next] = struct{}{}
		token = next
	}
}

func (a *activities) listProjectBMs(ctx context.Context, client *client, projectID string) ([]*v1.BM, error) {
	var items []*v1.BM
	seen := map[string]struct{}{}
	for token := ""; ; {
		callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
		response, err := client.bms.ListBMs(callCtx, &v1.ListBMsRequest{
			ProjectId: projectID,
			PageSize:  pageSize,
			PageToken: token,
		})
		cancel()
		if err != nil {
			return nil, fmt.Errorf("list Firebird BMs in project %q: %w", projectID, err)
		}
		items = append(items, response.GetItems()...)
		next := response.GetNextPageToken()
		if next == "" {
			return items, nil
		}
		if _, repeated := seen[next]; repeated {
			return nil, fmt.Errorf("list Firebird BMs in project %q: repeated page token", projectID)
		}
		seen[next] = struct{}{}
		token = next
	}
}

func (a *activities) getBMByID(ctx context.Context, client *client, projectID, bmID string) (*v1.BM, error) {
	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := client.bms.GetBM(callCtx, &v1.GetBMRequest{ProjectId: projectID, BmId: bmID})
	if err != nil {
		return nil, fmt.Errorf("get Firebird BM %q: %w", bmID, err)
	}
	return response.GetBm(), nil
}

func convertBMs(items []*v1.BM) []*BM {
	result := make([]*BM, 0, len(items))
	for _, item := range items {
		result = append(result, bmFromProto(item))
	}
	return result
}
