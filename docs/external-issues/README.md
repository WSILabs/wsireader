# Issue drafts for other projects

These are problems found in other projects while building wsireader, written
up as issues for those projects but not yet filed. wsireader works around
each one, so none of them blocks it; the maintainer files them when there's
time. The WSILabs repos keep these drafts in the same place,
`docs/external-issues/`, in the same form.

Each draft is one file named `<project>-<slug>.md`. It starts with this
header, then has the issue text as it would be filed:

```markdown
- **Project:** <name>, <repo URL>
- **Status:** draft | filed <issue URL> | dropped (why)
- **Priority:** low
- **Found:** <date>, <how: the work, test or sample that showed it>
- **Owner:** <the repo or session that wrote it>
```

Write the issue for that project's maintainers. Say:
- what happens;
- how to reproduce it with their tool alone (or a reference tool, such as
  libjxl's `jxlinfo`);
- what was expected and why, citing a spec section or their own docs.

Keep wsireader's workaround out of the issue text. If it helps, note it under
the header.

When a draft is filed or dropped, update its status. Don't delete the file.

## Drafts

- [dcmjs-commands-jpegxl-xyb-label.md](dcmjs-commands-jpegxl-xyb-label.md):
  lossy JPEG XL frames are coded in XYB but labeled RGB.
