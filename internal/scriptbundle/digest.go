// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
)

const digestDomain = "maestro-script-bundle\x00v1"

// digestBundle hashes normalized release semantics and sorted logical
// name/content pairs. Source-selection paths and client origin are intentionally
// not release content.
//
// The preimage is domain || uint64/string fields, where each string is encoded
// as an unsigned 64-bit big-endian byte length followed by its UTF-8 bytes.
// Lists start with an unsigned 64-bit count. This makes the contract
// deterministic across languages without relying on a JSON encoder.
func digestBundle(manifest ScriptBundleManifest, scripts []Script) Digest {
	hasher := sha256.New()
	writeString(hasher, digestDomain)
	writeUint64(hasher, uint64(manifest.SchemaVersion))

	writeUint64(hasher, uint64(len(manifest.Compatibility.RequiredModules)))
	for _, module := range manifest.Compatibility.RequiredModules {
		writeString(hasher, module)
	}

	writeUint64(hasher, uint64(len(scripts)))
	for _, script := range scripts {
		writeString(hasher, script.Name)
		writeString(hasher, script.Content)
	}

	return Digest(fmt.Sprintf("%x", hasher.Sum(nil)))
}

func writeString(hasher hash.Hash, value string) {
	writeUint64(hasher, uint64(len(value)))
	_, _ = hasher.Write([]byte(value))
}

func writeUint64(hasher hash.Hash, value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	_, _ = hasher.Write(encoded[:])
}
