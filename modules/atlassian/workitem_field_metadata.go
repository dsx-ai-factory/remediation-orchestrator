// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
)

// WorkItemFieldMetadata The metadata describing an issue field for createmeta.
type WorkItemFieldMetadata struct {
	// AllowedValues The list of values allowed in the field.
	AllowedValues []any `json:"allowedValues,omitempty"`

	// AutoCompleteUrl The URL that can be used to automatically complete the field.
	AutoCompleteUrl string `json:"autoCompleteUrl,omitempty"`

	// Configuration The configuration properties.
	Configuration map[string]any `json:"configuration,omitempty"`

	// DefaultValue The default value of the field.
	DefaultValue any `json:"defaultValue,omitempty"`

	// FieldId The field id.
	FieldID string `json:"fieldId,omitempty"`

	// HasDefaultValue Whether the field has a default value.
	HasDefaultValue bool `json:"hasDefaultValue,omitempty"`

	// Key The key of the field.
	Key string `json:"key,omitempty"`

	// Name The name of the field.
	Name string `json:"name,omitempty"`

	// Operations The list of operations that can be performed on the field.
	Operations []string `json:"operations,omitempty"`

	// Required Whether the field is required.
	Required bool `json:"required,omitempty"`

	// Schema The data type of the field.
	Schema *models.IssueFieldSchemaScheme `json:"schema,omitempty"`
}
