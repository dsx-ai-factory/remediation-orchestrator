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
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

type JWT struct {
	Secret  []byte
	Issuer  string
	Subject string
	Expiry  time.Duration
}

var jwtSigningMethod = jwt.SigningMethodHS256

func (j *JWT) GenerateToken(now time.Time) (string, error) {
	expiresAt := jwt.NewNumericDate(now.Add(j.Expiry))
	issuedAt := jwt.NewNumericDate(now)
	claims := jwt.RegisteredClaims{Issuer: j.Issuer, Subject: j.Subject, ExpiresAt: expiresAt, IssuedAt: issuedAt}
	token := jwt.NewWithClaims(jwtSigningMethod, claims)
	tokenString, err := token.SignedString(j.Secret)
	if err != nil {
		return "", err
	}

	return tokenString, nil
}

func (j *JWT) ValidateToken(token string) error {
	keyFunc := func(t *jwt.Token) (interface{}, error) {
		return j.Secret, nil
	}

	_, err := jwt.Parse(
		token,
		keyFunc,
		jwt.WithValidMethods([]string{jwtSigningMethod.Alg()}),
	)
	if err != nil {
		return fmt.Errorf("failed to parse token: %w", err)
	}

	return nil
}

// ParseUnverifiedClaims extracts claims from a JWT token without verifying the signature.
// This is useful when you only need to read the claims and the token is already verified
// by a trusted proxy (like nvproxy).
func ParseUnverifiedClaims(tokenStr string) (map[string]interface{}, error) {
	parser := &jwt.Parser{}
	token, _, err := parser.ParseUnverified(tokenStr, jwt.MapClaims{})
	if err != nil {
		return nil, fmt.Errorf("failed to parse token: %w", err)
	}

	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, fmt.Errorf("failed to parse claims")
	}

	return claims, nil
}

// ExtractEmailFromClaims extracts the email from JWT claims if present, or falls back to the azp claim if present.
func ExtractEmailFromClaims(claims map[string]any) (string, bool) {
	if email, ok := claims["email"].(string); ok && email != "" {
		return email, true
	}

	if azp, ok := claims["azp"].(string); ok && azp != "" {
		return "azp:" + azp, true
	}

	return "", false
}
