// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/xi2/xz"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/version"
)

const postgreSQLVersion = "16.8.0"

// defaultPostgreSQLRepository is Maven Central, the embedded-postgres default.
const defaultPostgreSQLRepository = "https://repo1.maven.org/maven2"

type postgreSQLPin struct {
	artifact string
	sha256   string
}

// postgreSQLPins are the jar hashes third_party/embedded_postgres/repositories.bzl
// pins; change them together.
var postgreSQLPins = map[string]postgreSQLPin{
	"linux/amd64":  {artifact: "embedded-postgres-binaries-linux-amd64", sha256: "b00afe061174823aee98b2a83ba880e1064219892fe5664e6431c0d63db706dd"},
	"linux/arm64":  {artifact: "embedded-postgres-binaries-linux-arm64v8", sha256: "020308ceabeb89869a5f72510cb4f62b93591ad5649bb6b9d6eb17e2669262cd"},
	"darwin/amd64": {artifact: "embedded-postgres-binaries-darwin-amd64", sha256: "986086375a13c760eaf3771179be27fe033b3abc89adbbf0a14de385101392d5"},
	"darwin/arm64": {artifact: "embedded-postgres-binaries-darwin-arm64v8", sha256: "346d79900af11848aade208e0ed6dfef7146462dc192929d08b960f16a521f01"},
}

func postgreSQLDirectory(cacheRoot string) string {
	return filepath.Join(cacheRoot, "maestroctl", "postgresql-"+postgreSQLVersion+"-"+runtime.GOOS+"-"+runtime.GOARCH)
}

func preparePostgreSQL(ctx context.Context, stderr io.Writer) error {
	pin, ok := postgreSQLPins[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return fmt.Errorf("scripts test does not support PostgreSQL on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	repository := os.Getenv("MAESTROCTL_POSTGRESQL_REPOSITORY")
	if repository == "" {
		repository = defaultPostgreSQLRepository
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	_, err = installPostgreSQL(ctx, stderr, repository, cacheRoot, pin)
	return err
}

// installPostgreSQL returns the cached PostgreSQL tree, downloading the pinned
// jar from a Maven repository only when the tree is not cached yet. The tree is
// renamed into place, so it exists only when complete.
func installPostgreSQL(ctx context.Context, stderr io.Writer, repository, cacheRoot string, pin postgreSQLPin) (string, error) {
	target := postgreSQLDirectory(cacheRoot)
	if _, err := os.Stat(filepath.Join(target, "bin", "pg_ctl")); err == nil {
		return target, nil
	}
	base, err := url.Parse(repository)
	if err != nil {
		// url.Parse errors quote the raw URL, which may hold credentials.
		return "", errors.New("MAESTROCTL_POSTGRESQL_REPOSITORY is not a valid URL")
	}
	jarURL := base.JoinPath("io/zonky/test/postgres", pin.artifact, postgreSQLVersion, pin.artifact+"-"+postgreSQLVersion+".jar")
	fmt.Fprintf(stderr, "Downloading PostgreSQL %s from %s\n", postgreSQLVersion, jarURL.Redacted())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, jarURL.String(), http.NoBody)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "maestroctl/"+version.Version)
	// The client sends URL userinfo as basic auth and redacts it from errors.
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("download PostgreSQL: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download PostgreSQL from %s: %s", jarURL.Redacted(), response.Status)
	}
	jar, err := io.ReadAll(response.Body)
	if err != nil {
		return "", fmt.Errorf("download PostgreSQL: %w", err)
	}
	if sum := sha256.Sum256(jar); hex.EncodeToString(sum[:]) != pin.sha256 {
		return "", fmt.Errorf("PostgreSQL jar from %s has SHA-256 %x, want %s", jarURL.Redacted(), sum, pin.sha256)
	}
	if err = os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}
	temporary, err := os.MkdirTemp(filepath.Dir(target), ".postgresql-")
	if err != nil {
		return "", err
	}
	if err := extractPostgreSQL(jar, temporary); err != nil {
		return "", errors.Join(fmt.Errorf("extract PostgreSQL: %w", err), os.RemoveAll(temporary))
	}
	if err := os.Rename(temporary, target); err != nil {
		// A concurrent run may have installed the same tree first.
		if _, statErr := os.Stat(filepath.Join(target, "bin", "pg_ctl")); statErr != nil {
			return "", errors.Join(err, os.RemoveAll(temporary))
		}
		if err := os.RemoveAll(temporary); err != nil {
			return "", err
		}
	}
	return target, nil
}

// extractPostgreSQL unpacks the .txz inside a Zonky jar. The pinned hash fixes
// the content, which holds only directories, regular files and symlinks.
func extractPostgreSQL(jar []byte, destination string) error {
	archive, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
	if err != nil {
		return err
	}
	for _, file := range archive.File {
		if !strings.HasSuffix(file.Name, ".txz") {
			continue
		}
		compressed, err := file.Open()
		if err != nil {
			return err
		}
		defer compressed.Close()
		decompressed, err := xz.NewReader(compressed, 0)
		if err != nil {
			return err
		}
		reader := tar.NewReader(decompressed)
		for {
			header, err := reader.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			path := filepath.Join(destination, filepath.FromSlash(header.Name))
			if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			switch header.Typeflag {
			case tar.TypeDir:
				err = os.MkdirAll(path, 0o755)
			case tar.TypeSymlink:
				err = os.Symlink(header.Linkname, path)
			case tar.TypeReg:
				var out *os.File
				if out, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, header.FileInfo().Mode().Perm()); err == nil {
					_, err = io.Copy(out, reader)
					err = errors.Join(err, out.Close())
				}
			default:
				err = fmt.Errorf("unexpected entry %s", header.Name)
			}
			if err != nil {
				return err
			}
		}
	}
	return errors.New("jar has no .txz archive")
}
