// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jwtutil

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

func TestGenerateToken(t *testing.T) {
	testJWT := &JWT{
		Secret:  []byte("test"),
		Issuer:  "test",
		Subject: "test",
		Expiry:  5 * time.Minute,
	}

	tokenString, err := testJWT.GenerateToken(time.Now())
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	parsedToken, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		return testJWT.Secret, nil
	}, jwt.WithValidMethods([]string{jwtSigningMethod.Alg()}))
	if err != nil {
		t.Errorf("failed to parse generated token: %v", err)
	}

	if !parsedToken.Valid {
		t.Error("generated token should be valid, but was invalid")
	}

	if claims, ok := parsedToken.Claims.(jwt.MapClaims); ok {
		issuer, _ := claims["iss"].(string)
		subject, _ := claims["sub"].(string)

		if issuer != testJWT.Issuer {
			t.Errorf("expected Issuer to be '%s', got: %s", testJWT.Issuer, issuer)
		}
		if subject != testJWT.Subject {
			t.Errorf("expected Subject to be '%s', got: %s", testJWT.Subject, subject)
		}
	} else {
		t.Error("claims could not be converted to jwt.MapClaims")
	}
}

func TestValidateToken(t *testing.T) {
	testJWT := &JWT{
		Secret:  []byte("test"),
		Issuer:  "test",
		Subject: "test",
		Expiry:  5 * time.Minute,
	}
	validToken, err := testJWT.GenerateToken(time.Now())
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	t.Run("Valid token", func(t *testing.T) {
		err = testJWT.ValidateToken(validToken)
		if err != nil {
			t.Errorf("expected no error for valid token, got: %v", err)
		}
	})
	t.Run("Invalid token", func(t *testing.T) {
		err = testJWT.ValidateToken("malformed.token")
		if err == nil || !strings.Contains(err.Error(), "token contains an invalid number of segments") {
			t.Errorf("expected an error for invalid token, got %v", err)
		}
	})

	testJWT = &JWT{
		Secret:  []byte("test"),
		Issuer:  "test",
		Subject: "test",
		Expiry:  -5 * time.Minute,
	}
	t.Run("Expired token", func(t *testing.T) {
		expiredToken, err := testJWT.GenerateToken(time.Now())
		if err != nil {
			t.Fatalf("failed to generate expired token: %v", err)
		}
		err = testJWT.ValidateToken(expiredToken)
		if err == nil || !strings.Contains(err.Error(), "Token is expired") {
			t.Errorf("expected an error for expired token, got %v", err)
		}
	})
}
