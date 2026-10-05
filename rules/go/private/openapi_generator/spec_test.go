// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package openapi_generator

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAPISpec(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v31/pet":
			if r.Method == http.MethodPost {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`{
					"id": 123,
					"name": "Fluffy",
					"photoUrls": ["https://example.com/photo1.jpg"],
					"status": "available"
				}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockServer.Close()

	cfg := NewConfiguration()
	cfg.Servers = ServerConfigurations{
		{
			URL:         mockServer.URL + "/api/v31",
			Description: "Test server",
		},
	}

	client := NewAPIClient(cfg)

	pet := NewPet("Fluffy", []string{"https://example.com/photo1.jpg"})
	pet.SetStatus("available")

	ctx := context.Background()
	addedPet, resp, err := client.PetAPI.AddPet(ctx).Pet(*pet).Execute()
	if err != nil {
		t.Fatalf("Failed to add pet: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status code %d, got %d", http.StatusOK, resp.StatusCode)
	}

	if addedPet == nil {
		t.Fatal("Expected pet response, got nil")
	}

	if addedPet.GetName() != "Fluffy" {
		t.Errorf("Expected pet name 'Fluffy', got '%s'", addedPet.GetName())
	}

	if addedPet.GetId() != 123 {
		t.Errorf("Expected pet ID 123, got %d", addedPet.GetId())
	}
}
