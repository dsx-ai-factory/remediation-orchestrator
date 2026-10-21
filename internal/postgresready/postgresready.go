// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package postgresready probes authenticated PostgreSQL access without changing the schema.
package postgresready

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
)

type connection interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Close(context.Context) error
}

type connector func(context.Context, *pgx.ConnConfig) (connection, error)

var (
	errMissingConnectionString = errors.New("PostgreSQL readiness requires MAESTRO_DB_CONNECTION_STRING")
	errInvalidConnectionString = errors.New("invalid PostgreSQL readiness connection configuration")
)

// Options bounds each probe and, when Wait is positive, the complete retry loop.
// Secret identity is used only in the deadline diagnostic; it contains no credentials.
type Options struct {
	Timeout, Wait, Interval                time.Duration
	SecretNamespace, SecretName, SecretKey string
}

type pgxConnection struct {
	*pgx.Conn
}

func (c *pgxConnection) Close(ctx context.Context) error {
	// A canceled query marks pgx closed before its asynchronous cancellation
	// finishes. Close the socket within this probe's budget in that case too.
	defer c.PgConn().Conn().Close()
	return c.Conn.Close(ctx)
}

func connectPostgres(ctx context.Context, cfg *pgx.ConnConfig) (connection, error) {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &pgxConnection{Conn: conn}, nil
}

// Run probes the unchanged connection string, retrying only when Wait is positive.
// One-shot success is silent. Wait mode writes fixed progress messages to stdout.
// Returned errors exclude driver text and connection strings, which can contain credentials.
func Run(ctx context.Context, connectionString string, options Options, stdout io.Writer) error {
	return run(ctx, connectionString, options, stdout, connectPostgres)
}

func run(ctx context.Context, connectionString string, options Options, stdout io.Writer, connect connector) error {
	if options.Timeout <= 0 || options.Wait < 0 || options.Interval < 0 ||
		(options.Wait > 0 && options.Interval == 0) || (options.Wait == 0 && options.Interval > 0) {
		return errors.New("invalid PostgreSQL readiness time budgets")
	}
	if options.Wait == 0 {
		return check(ctx, connectionString, options.Timeout, connect)
	}
	identity := func(value string) string {
		if value == "" {
			return "?"
		}
		return value
	}
	waitCtx, cancel := context.WithTimeout(ctx, options.Wait)
	defer cancel()
	for attempt := 1; waitCtx.Err() == nil; attempt++ {
		err := check(waitCtx, connectionString, options.Timeout, connect)
		if ctx.Err() != nil {
			return errors.New("PostgreSQL readiness canceled")
		}
		if errors.Is(err, errMissingConnectionString) || errors.Is(err, errInvalidConnectionString) {
			return fmt.Errorf("%w; check Secret %s/%s key %s", err,
				identity(options.SecretNamespace), identity(options.SecretName), identity(options.SecretKey))
		}
		if err == nil {
			fmt.Fprintln(stdout, "PostgreSQL authenticated SELECT 1 ready")
			return nil
		}
		fmt.Fprintf(stdout, "Waiting for authenticated PostgreSQL access (attempt %d)\n", attempt)
		timer := time.NewTimer(options.Interval)
		select {
		case <-waitCtx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
	if ctx.Err() != nil {
		return errors.New("PostgreSQL readiness canceled")
	}
	return fmt.Errorf(
		"PostgreSQL authenticated SELECT 1 did not succeed within %gs (readiness.timeoutSeconds); check Secret %s/%s key %s: its credentials, the database it names and any TLS files the connection string references",
		options.Wait.Seconds(), identity(options.SecretNamespace), identity(options.SecretName), identity(options.SecretKey),
	)
}

func check(ctx context.Context, connectionString string, timeout time.Duration, connect connector) (resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if connectionString == "" {
		return errMissingConnectionString
	}
	cfg, err := pgx.ParseConfig(connectionString)
	if err != nil {
		return errInvalidConnectionString
	}
	conn, err := connect(ctx, cfg)
	if err != nil {
		return errors.New("PostgreSQL readiness connection failed")
	}
	defer func() {
		if err := conn.Close(ctx); err != nil && resultErr == nil {
			resultErr = errors.New("PostgreSQL readiness connection cleanup failed")
		}
	}()
	var value int
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&value); err != nil || value != 1 {
		return errors.New("PostgreSQL authenticated SELECT 1 failed")
	}
	return nil
}
