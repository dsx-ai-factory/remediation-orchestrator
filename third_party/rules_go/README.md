# rules_go Patches

## add_xunit_viewer_to_go_test.patch

### What it does

This patch modifies the `go_test` rule in rules_go to add optional xunit-viewer integration for enhanced test output formatting. It creates a wrapper script around the test binary that:

1. Executes the Go test binary normally
2. If `xunit_viewer` is configured and XML test output is available (`XML_OUTPUT_FILE`), displays formatted test results using xunit-viewer
3. Silences the normal test output when xunit-viewer will display formatted results
4. Preserves the original test exit code

The patch adds an optional `xunit_viewer` attribute to `go_test` rules, allowing teams to configure a custom test reporter without modifying the core test execution logic.

### How to regenerate the patch

When upgrading to a new version of rules_go:

1. Update the version variables in `add_xunit_viewer_to_go_test_generate.sh`:
   - `CURRENT_VERSION`: The rules_go version this patch currently applies to
   - `NEW_VERSION`: The new rules_go version you want to upgrade to

2. Run the generation script:
   ```bash
   ./add_xunit_viewer_to_go_test_generate.sh
   ```

3. The script will:
   - Clone rules_go to a temporary directory
   - Apply the current patch to the CURRENT_VERSION
   - Attempt to rebase the changes onto NEW_VERSION
   - Regenerate the patch file

4. Review the regenerated patch for any conflicts or changes needed

5. Update `CURRENT_VERSION` in the script to match `NEW_VERSION` for future upgrades
