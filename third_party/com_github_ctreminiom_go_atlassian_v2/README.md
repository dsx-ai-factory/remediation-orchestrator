This directory contains patches for https://github.com/ctreminiom/go-atlassian.

Patches include:
* A patch to add additional fields to RequestScheme. These exist in Jira's JSON, but aren't present in go-atlassian.
* Adds comment properties (v2 and v3). Lots of Jira objects have entity properties but that isn't always reflected in go-atlassian. Comment properties store information about if a comment is public or private.
* Changelog From/To can actually be null or empty string. Changes those types from string to *string to account for this.
* Updates issue so it uses the correct attachment type (it was using Confluence attachments which are slightly different in schema from issue attachments).

The produce the path file:
1. clone the repository and make the appropriate change.
1. execute `git diff -p  > my-changes.patch` to produce a patch file.
1. copy the patch file into this repository.
1. update MODULE.bazel to map the patch onto the module. 

```
go_deps.module_override(
    patches = [
        "//third_party/com_github_ctreminiom_go_atlassian_v2:models_data_time_scheme_marshal.patch",
    ],
    path = "github.com/ctreminiom/go-atlassian/v2",
    patch_strip = 1,
)
```