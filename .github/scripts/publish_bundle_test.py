# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Offline bundle tests using the real layout writer and an in-memory ORAS stand-in."""

import io
import os
import sys
import tarfile
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import publish_bundle as pb
from publish_bundle import oci, publish

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "helm/bazel/tests"))
import image_fixture

SHA = "1a" * 20
VERSION = "1.2.0-rc.1"
REGISTRY = "nvcr.io/example/private"
KEY = "test-key"


class BundleTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.bundle = self.root / "output/bundle"
        self.args = SimpleNamespace(bundle=self.bundle, sha=SHA, version=VERSION, yq="yq", oras="oras")
        self.registry = {}
        self.log = io.StringIO()

    def build(self, *, arches=("amd64", "arm64"), pin=None, alias=None, revision=SHA, legacy=False):
        image = oci.Layout(self.root / "image")
        manifests = [image_fixture.image(image.blobs, arch)[0] for arch in arches]
        index = image.add_bytes(
            oci.INDEX, oci.encode({"schemaVersion": 2, "mediaType": oci.INDEX, "manifests": manifests})
        )
        image.finish(index, self.root / "image.digest")
        charts = []
        names = {"remediation-orchestrator", "remediation-orchestrator-bootstrap"} if legacy else pb.CHARTS
        for name in sorted(names):
            metadata = {"name": name, "version": VERSION, "appVersion": VERSION, "annotations": {pb.REVISION: revision}}
            values = {"image": {"tag": "", "digest": pin or index["digest"]}}
            files = [("Chart.yaml", metadata), ("values.yaml", values)]
            if alias:
                files.append((alias, {}))
            archive = self.root / "chart.tgz"
            with tarfile.open(archive, "w:gz") as tar:
                for path, content in files:
                    entry = tarfile.TarInfo(name + "/" + path)
                    data = oci.encode(content)
                    entry.size = len(data)
                    tar.addfile(entry, io.BytesIO(data))
            config = self.root / "metadata.json"
            config.write_bytes(oci.encode(metadata))
            layout, digest = self.root / name, self.root / (name + ".digest")
            oci.chart(SimpleNamespace(archive=archive, metadata=config, layout=layout, digest=digest))
            charts.append((layout, digest))
        parameters = self.root / "parameters.json"
        parameters.write_bytes(
            oci.encode(
                {
                    "charts": sorted(pb.CHARTS),
                    "subject": "bundle",
                    "image": {"name": "server", "acquisition": "local-build-target"},
                }
            )
        )
        oci.bundle(
            SimpleNamespace(
                provenance_parameters=parameters,
                chart=charts,
                image=image.root,
                layout=self.bundle,
                digest=self.bundle.with_suffix(".digest"),
                provenance=self.bundle.with_suffix(".provenance.json"),
            )
        )

    def invoke(self, registry=REGISTRY):
        def yaml_to_json(command, **kwargs):
            self.assertEqual(command[0], "yq")
            self.assertEqual(kwargs["env"], {})
            return SimpleNamespace(stdout=kwargs["input"])

        def copy(layout, digest, reference):
            self.assertNotIn("NGC_API_KEY", os.environ)
            self.registry[reference] = digest

        def fetch(reference):
            return (self.bundle / "blobs/sha256" / oci.hex_of(reference.split("@")[1])).read_bytes()

        with (
            patch.dict(os.environ, NGC_API_KEY=KEY, NVCR_REGISTRY=registry),
            patch.object(pb.subprocess, "run", side_effect=yaml_to_json),
            patch.object(publish.Oras, "resolve", side_effect=self.registry.get),
            patch.object(publish.Oras, "copy", side_effect=copy),
            patch.object(publish.Oras, "fetch_manifest", side_effect=fetch),
            redirect_stdout(self.log),
        ):
            pb.run(self.args)

    def test_destinations_redaction_and_idempotent_retry(self):
        self.build()
        self.invoke()
        self.assertEqual(
            set(self.registry),
            {
                f"{REGISTRY}/remediation-orchestrator-image:{VERSION}",
                f"{REGISTRY}/remediation-orchestrator-chart:{VERSION}",
                f"{REGISTRY}/remediation-orchestrator-bootstrap:{VERSION}",
            },
        )
        self.invoke()
        text = self.log.getvalue()
        self.assertEqual(text.count("pushed"), 3)
        self.assertEqual(text.count("unchanged"), 3)
        self.assertIn(SHA, text)
        self.assertNotIn(REGISTRY, text)
        self.assertNotIn(KEY, text)

    def test_legacy_chart_at_same_version_is_untouched(self):
        self.build()
        old = f"{REGISTRY}/remediation-orchestrator:{VERSION}"
        self.registry[old] = "sha256:" + "a" * 64
        self.invoke()
        self.assertEqual(self.registry[old], "sha256:" + "a" * 64)
        self.assertEqual(len(self.registry), 4)

    def test_conflict_prevents_all_copies(self):
        self.build()
        for path in (
            "remediation-orchestrator-image",
            "remediation-orchestrator-chart",
            "remediation-orchestrator-bootstrap",
        ):
            with self.subTest(path=path):
                existing = {f"{REGISTRY}/{path}:{VERSION}": "sha256:" + "b" * 64}
                self.registry = existing.copy()
                with self.assertRaises(SystemExit) as error:
                    self.invoke()
                self.assertEqual(self.registry, existing)
                self.assertNotIn(REGISTRY, str(error.exception))

    def test_invalid_outputs_prevent_authentication(self):
        for options in [
            {"legacy": True},
            {"arches": ("amd64",)},
            {"arches": ("amd64", "amd64")},
            {"revision": "b" * 40},
            {"pin": "sha256:" + "0" * 64},
            *({"alias": path} for path in ("./values.yaml", "/values.yaml", "values.yaml", "requirements.yaml")),
        ]:
            with self.subTest(options=options), tempfile.TemporaryDirectory() as temp:
                self.root = Path(temp)
                self.bundle = self.args.bundle = self.root / "output/bundle"
                self.build(**options)
                with patch.object(publish, "publish_paths") as publisher, self.assertRaises(SystemExit):
                    self.invoke()
                publisher.assert_not_called()

    def test_registry_path_and_file_safety(self):
        self.build()
        for registry in ("", "example.org/org/team", "nvcr.io/org/../team", "nvcr.io/org/team:tag"):
            with self.assertRaises(SystemExit):
                self.invoke(registry)
        path = self.bundle / "link"
        path.symlink_to(self.bundle / "index.json")
        with self.assertRaises(SystemExit):
            self.invoke()
        path.unlink()
        os.link(self.bundle / "index.json", path)
        with self.assertRaises(SystemExit):
            self.invoke()
        path.unlink()
        for blob in (self.bundle / "blobs/sha256").iterdir():
            blob.write_bytes(b"corrupt")
        with self.assertRaises(SystemExit):
            self.invoke()
        self.assertFalse(self.registry)


if __name__ == "__main__":
    unittest.main()
