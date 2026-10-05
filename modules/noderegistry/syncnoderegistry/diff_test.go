// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package syncnoderegistry

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Define a faux universe approximating files and users.
type (
	fauxEmail struct {
		Username string
		Domain   string
	}

	fauxUser struct {
		Name   string
		Emails map[string]*fauxEmail
	}

	fauxFile struct {
		Content      string
		LastModified time.Time
		Owners       []*fauxUser
	}

	fauxFolder struct {
		Files      []fauxFile
		Subfolders []fauxFolder
		Owners     []*fauxUser
	}
)

// Define some characters.
var (
	UserAlice = &fauxUser{
		"Alice",
		map[string]*fauxEmail{
			"home": {"alice", "wonder.land"},
			"work": {"alice", "company.com"},
		},
	}
	UserBob = &fauxUser{
		"Bob",
		map[string]*fauxEmail{
			"home": {"iambob", "example.com"},
			"work": {"robert", "company.com"},
		},
	}
	UserCharlie = &fauxUser{
		"Charlie",
		map[string]*fauxEmail{
			"work":     {"charles", "acme.com"},
			"vacation": {"dev", "null.io"},
		},
	}
)

// Copy functions.

func copyEmails(emails map[string]*fauxEmail) map[string]*fauxEmail {
	copy := map[string]*fauxEmail{}
	maps.Copy(copy, emails)
	return copy
}

func copyUser(user *fauxUser) *fauxUser {
	return &fauxUser{
		Name:   user.Name,
		Emails: copyEmails(user.Emails),
	}
}

// Common diffing functions.
func diffEmailsFunc(baseEmail *fauxEmail, newEmail *fauxEmail) (diffType, error) {
	baseEmailAddress := fmt.Sprintf("%s@%s", baseEmail.Username, baseEmail.Domain)
	newEmailAddress := fmt.Sprintf("%s@%s", newEmail.Username, newEmail.Domain)
	return diffValues(baseEmailAddress, newEmailAddress), nil
}

func diffUsersFunc(baseUser *fauxUser, newUser *fauxUser) (diffType, error) {
	emailsDiff, err := diffMapsWithFunc(baseUser.Emails, newUser.Emails, diffEmailsFunc, true)
	if err != nil {
		return nil, fmt.Errorf("failed to diff emails: %w", err)
	}
	return diffStructs(map[string]diffType{
		"name":   diffValues(baseUser.Name, newUser.Name),
		"emails": emailsDiff,
	})
}

func TestDiffBasicStructs(t *testing.T) {
	t.Run("same user", func(t *testing.T) {
		diff, err := diffUsersFunc(UserAlice, UserAlice)
		assert.NoError(t, err)
		assert.Nil(t, diff)
	})
	t.Run("update user name", func(t *testing.T) {
		updatedAlice := copyUser(UserAlice)
		updatedAlice.Name = "Alicia"
		diff, err := diffUsersFunc(UserAlice, updatedAlice)
		assert.NoError(t, err)
		assert.Equal(t, &CollectionDiff[string]{
			ItemsChanged: map[string]diffType{
				"name": &ValueDiff[string]{
					BaseValue: "Alice",
					NewValue:  "Alicia",
				},
			},
		}, diff)
	})
	t.Run("add user email", func(t *testing.T) {
		updatedAlice := copyUser(UserAlice)
		updatedAlice.Emails["throwaway"] = &fauxEmail{"elice", "throwaway.com"}
		diff, err := diffUsersFunc(UserAlice, updatedAlice)
		assert.NoError(t, err)
		t.Logf("diff: %+v", diff)
		assert.Equal(t, &CollectionDiff[string]{
			ItemsChanged: map[string]diffType{
				"emails": &CollectionDiff[string]{
					KeysAdded: []string{"throwaway"},
				},
			},
		}, diff)
	})
	t.Run("remove user email", func(t *testing.T) {
		updatedAlice := copyUser(UserAlice)
		delete(updatedAlice.Emails, "work")
		diff, err := diffUsersFunc(UserAlice, updatedAlice)
		assert.NoError(t, err)
		assert.Equal(t, &CollectionDiff[string]{
			ItemsChanged: map[string]diffType{
				"emails": &CollectionDiff[string]{
					KeysRemoved: []string{"work"},
				},
			},
		}, diff)
	})
	t.Run("change user email", func(t *testing.T) {
		updatedAlice := copyUser(UserAlice)
		updatedAlice.Emails["work"] = &fauxEmail{"alice", "newcompany.com"}
		diff, err := diffUsersFunc(UserAlice, updatedAlice)
		assert.NoError(t, err)
		assert.Equal(t, &CollectionDiff[string]{
			ItemsChanged: map[string]diffType{
				"emails": &CollectionDiff[string]{
					ItemsChanged: map[string]diffType{
						"work": &ValueDiff[string]{
							BaseValue: "alice@company.com",
							NewValue:  "alice@newcompany.com",
						},
					},
				},
			},
		}, diff)
	})
	t.Run("change user entirely", func(t *testing.T) {
		diff, err := diffUsersFunc(UserAlice, UserCharlie)
		assert.NoError(t, err)
		assert.Equal(t, &CollectionDiff[string]{
			ItemsChanged: map[string]diffType{
				"name": &ValueDiff[string]{
					BaseValue: "Alice",
					NewValue:  "Charlie",
				},
				"emails": &CollectionDiff[string]{
					KeysAdded:   []string{"vacation"},
					KeysRemoved: []string{"home"},
					ItemsChanged: map[string]diffType{
						"work": &ValueDiff[string]{
							BaseValue: "alice@company.com",
							NewValue:  "charles@acme.com",
						},
					},
				},
			},
		}, diff)
	})
}

func userKeyFunc(user *fauxUser) string {
	return user.Name
}

func TestDiffSlices(t *testing.T) {
	t.Run("empty slices", func(t *testing.T) {
		var baseUsers []*fauxUser
		var newUsers []*fauxUser
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, diffUsersFunc, true)
		assert.NoError(t, err)
		assert.Nil(t, diff)
	})
	t.Run("add user", func(t *testing.T) {
		baseUsers := []*fauxUser{UserAlice}
		newUsers := []*fauxUser{UserAlice, UserBob}
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, diffUsersFunc, true)
		assert.NoError(t, err)
		assert.Equal(t, &CollectionDiff[string]{
			KeysAdded: []string{"Bob"},
		}, diff)
	})
	t.Run("remove user", func(t *testing.T) {
		baseUsers := []*fauxUser{UserBob, UserCharlie}
		newUsers := []*fauxUser{UserBob}
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, diffUsersFunc, true)
		assert.NoError(t, err)
		assert.Equal(t, &CollectionDiff[string]{
			KeysRemoved: []string{"Charlie"},
		}, diff)
	})

	// Test with a duplicate user.
	notBob := copyUser(UserCharlie)
	notBob.Name = "Bob"
	t.Run("duplicate user key error", func(t *testing.T) {
		baseUsers := []*fauxUser{UserBob, notBob}
		newUsers := []*fauxUser{UserBob, notBob}
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, diffUsersFunc, true)
		assert.Error(t, err)
		assert.Nil(t, diff)
	})
	t.Run("duplicate user key error non-strict", func(t *testing.T) {
		baseUsers := []*fauxUser{UserBob, notBob}
		newUsers := []*fauxUser{UserBob, notBob, UserAlice}
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, diffUsersFunc, false)
		assert.NoError(t, err)

		// collectionDiff, ok := diff.(*CollectionDiff[string])
		collectionDiff := diff
		// assert.True(t, ok)
		assert.NotEmpty(t, collectionDiff.Errors)
	})
	t.Run("duplicate user key error non-strict while adding user", func(t *testing.T) {
		baseUsers := []*fauxUser{UserBob, notBob}
		newUsers := []*fauxUser{UserBob, notBob, UserAlice}
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, diffUsersFunc, false)
		assert.NoError(t, err)

		// collectionDiff, ok := diff.(*CollectionDiff[string])
		collectionDiff := diff
		// assert.True(t, ok)
		assert.NotEmpty(t, collectionDiff.Errors)
		assert.Equal(t, []string{"Alice"}, collectionDiff.KeysAdded)
	})

	// Test with a broken diff function.
	faultyDiffUsersFunc := func(baseUser *fauxUser, newUser *fauxUser) (diffType, error) {
		if baseUser.Name == "Charlie" || newUser.Name == "Charlie" {
			return nil, fmt.Errorf("Charlie doesn't want to be diffed")
		}
		return diffUsersFunc(baseUser, newUser)
	}
	t.Run("broken diff function", func(t *testing.T) {
		baseUsers := []*fauxUser{UserCharlie, UserAlice}
		newUsers := []*fauxUser{UserCharlie, UserBob}
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, faultyDiffUsersFunc, true)
		assert.Error(t, err)
		assert.Nil(t, diff)
	})
	t.Run("broken diff function non-strict", func(t *testing.T) {
		baseUsers := []*fauxUser{UserCharlie, UserAlice}
		newUsers := []*fauxUser{UserCharlie, UserBob}
		diff, err := diffUnorderedSlicesWithFunc(baseUsers, newUsers, userKeyFunc, faultyDiffUsersFunc, false)
		assert.NoError(t, err)
		assert.NotNil(t, diff)

		// collectionDiff, ok := diff.(*CollectionDiff[string])
		collectionDiff := diff
		// assert.True(t, ok)
		assert.NotEmpty(t, collectionDiff.Errors)
		assert.Equal(t, []string{"Bob"}, collectionDiff.KeysAdded)
		assert.Equal(t, []string{"Alice"}, collectionDiff.KeysRemoved)
	})
}
