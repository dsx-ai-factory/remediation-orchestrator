# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import tempfile
import unittest
from pathlib import Path

from tools.modulecatalog import module_catalog


class ModuleCatalogTest(unittest.TestCase):
    def test_notices_preserve_authored_content_and_are_idempotent(self):
        entry = dict(
            name="llm",
            kind="family",
            lifecycle="experimental",
            source="modules/llm",
            external_setup="adaptation_required",
            reason="Needs a service.",
            prerequisites="Supply credentials.",
            guide="modules/llm",
        )
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            readme = root / "modules/llm/README.md"
            readme.parent.mkdir(parents=True)
            authored = '<a id="legacy-anchor"></a>\n\n# Models\n\n## Setup\n\nKeep these instructions.\n'
            readme.write_text(authored)
            first = module_catalog.outputs(root, [entry])
            updated = first["modules/llm/README.md"]
            self.assertTrue(updated.startswith('<a id="legacy-anchor"></a>\n\n# Models\n'))
            self.assertIn("**`llm*`: Adaptation required.**", updated)
            self.assertIn("## Setup\n\nKeep these instructions.", updated)
            readme.write_text(updated)
            self.assertEqual(first, module_catalog.outputs(root, [entry]))
            entry["reason"] = "Updated service requirement."
            changed = module_catalog.outputs(root, [entry])["modules/llm/README.md"]
            self.assertEqual(changed.count(module_catalog.START), 1)
            self.assertNotIn("Needs a service.", changed)
            self.assertIn("Updated service requirement.", changed)
            self.assertNotIn("> **Experimental**", changed)
            entry["lifecycle"] = "deprecated"
            deprecated = module_catalog.outputs(root, [entry])
            self.assertIn("> **Deprecated**", deprecated["modules/llm/README.md"])
            self.assertIn("| Deprecated |", deprecated[module_catalog.CATALOG])

    def test_catalog_explains_inventory_scope(self):
        page = module_catalog.render_catalog([])
        self.assertIn("nro-source-sbom.cdx.json", page)
        self.assertIn("including development and documentation dependencies", page.replace("\n", " "))
        self.assertIn("do not enforce loading", page)
        self.assertIn("at the release tag", page)
        self.assertIn("**Experimental**", page)
        self.assertIn("Lifecycle does not control loading", page)


if __name__ == "__main__":
    unittest.main()
