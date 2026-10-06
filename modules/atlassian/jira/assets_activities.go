// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/ctreminiom/go-atlassian/v2/assets"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

const (
	ActivityAssetsFilter = "assets.filter"
	ActivityAssetsGet    = "assets.get"
	ActivityAssetsFields = "assets.fields"
)

type (
	assetsFilterArgs struct {
		ConnectionName string
		WorkspaceID    string
		AQL            string
	}
	assetsFilterResult struct {
		Assets []*Asset
	}

	assetsGetArgs struct {
		ConnectionName string
		WorkspaceID    string
		ObjectID       string
	}
	assetsGetResult struct {
		Asset *Asset
	}

	assetsFieldsArgs struct {
		ConnectionName string
		WorkspaceID    string
		ObjectID       string
		Fields         []string
	}
	assetsFieldsResult struct {
		Values map[string]any
	}
)

func newAssetsClient(cfg *ConnectionConfig) (*assets.Client, error) {
	client, err := assets.New(&http.Client{Transport: otelhttp.NewTransport(nil)}, cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("could not create assets client: %w", err)
	}
	if err = cfg.Authentication.Configure(client.Auth); err != nil {
		return nil, fmt.Errorf("could not configure assets authentication: %w", err)
	}
	return client, nil
}

func registerAssetsActivities(w worker.Worker, configs map[string]*ConnectionConfig) {
	getClient := func(connName string) (*assets.Client, error) {
		cfg, ok := configs[connName]
		if !ok {
			return nil, fmt.Errorf("connection %q not found", connName)
		}
		if cfg.URL == "" {
			return nil, fmt.Errorf("connection %q has no URL configured", connName)
		}
		return newAssetsClient(cfg)
	}

	temporalutil.RegisterActivity(w, ModuleName, ActivityAssetsFilter, func(ctx context.Context, args assetsFilterArgs) (*assetsFilterResult, error) {
		client, err := getClient(args.ConnectionName)
		if err != nil {
			return nil, err
		}
		page, err := atlassian.ErrorFromResponseWithValue(client.Object.Filter(ctx, args.WorkspaceID, args.AQL, true, 0, 200))
		if err != nil {
			return nil, fmt.Errorf("assets filter: %w", err)
		}
		result := &assetsFilterResult{}
		for _, o := range page.Values {
			result.Assets = append(result.Assets, &Asset{
				ConnectionName: args.ConnectionName,
				WorkspaceID:    o.WorkspaceID,
				ID:             o.ID,
				GlobalID:       o.GlobalID,
			})
		}
		return result, nil
	}, temporalutil.DefaultFastTimeout)

	temporalutil.RegisterActivity(w, ModuleName, ActivityAssetsGet, func(ctx context.Context, args assetsGetArgs) (*assetsGetResult, error) {
		client, err := getClient(args.ConnectionName)
		if err != nil {
			return nil, err
		}
		o, err := atlassian.ErrorFromResponseWithValue(client.Object.Get(ctx, args.WorkspaceID, args.ObjectID))
		if err != nil {
			return nil, fmt.Errorf("assets get: %w", err)
		}
		return &assetsGetResult{
			Asset: &Asset{
				ConnectionName: args.ConnectionName,
				WorkspaceID:    o.WorkspaceID,
				ID:             o.ID,
				GlobalID:       o.GlobalID,
			},
		}, nil
	}, temporalutil.DefaultFastTimeout)

	temporalutil.RegisterActivity(w, ModuleName, ActivityAssetsFields, func(ctx context.Context, args assetsFieldsArgs) (*assetsFieldsResult, error) {
		client, err := getClient(args.ConnectionName)
		if err != nil {
			return nil, err
		}
		o, err := atlassian.ErrorFromResponseWithValue(client.Object.Get(ctx, args.WorkspaceID, args.ObjectID))
		if err != nil {
			return nil, fmt.Errorf("assets fields get: %w", err)
		}
		includeField := make(map[string]string, len(args.Fields))
		for _, f := range args.Fields {
			includeField[strings.ToLower(f)] = f
		}
		values := make(map[string]any)
		for _, attr := range o.Attributes {
			if attr.ObjectTypeAttribute == nil {
				continue
			}
			fieldName, ok := includeField[strings.ToLower(attr.ObjectTypeAttribute.Name)]
			if !ok && len(includeField) > 0 {
				continue
			}
			if fieldName == "" {
				fieldName = attr.ObjectTypeAttribute.Name
			}
			var rawValues []string
			for _, v := range attr.ObjectAttributeValues {
				switch {
				case v.Value != "":
					rawValues = append(rawValues, v.Value)
				case v.SearchValue != "":
					rawValues = append(rawValues, v.SearchValue)
				case v.DisplayValue != "":
					rawValues = append(rawValues, v.DisplayValue)
				}
			}
			typeName := ""
			if attr.ObjectTypeAttribute.DefaultType != nil {
				typeName = attr.ObjectTypeAttribute.DefaultType.Name
			}
			if coerced := reduceAssetFieldValues(typeName, rawValues); coerced != nil {
				values[fieldName] = coerced
			}
		}
		return &assetsFieldsResult{Values: values}, nil
	}, temporalutil.DefaultFastTimeout)
}
