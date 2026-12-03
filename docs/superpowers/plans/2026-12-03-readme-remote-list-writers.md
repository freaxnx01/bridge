# README remote.list writers Implementation Plan (#323)

**Goal:** the `remote.list` row of the README cache table names the same three writers as the `repo-meta.json` row.

**Files:** modify `README.md` (line 80). No tests (docs only).

### Task 1: Fix the row

- [ ] **Step 1:** In `README.md`, change

```markdown
| `remote.list` | `list -r [--refresh]` | cached union of all forge listings |
```

to

```markdown
| `remote.list` | `list -r [--refresh]`, `bridge --refresh`, `nav` (`r`/`^r`) | cached union of all forge listings |
```

- [ ] **Step 2:** Verify: `git diff --stat` shows `README.md | 2 +-` (one line changed), and
`grep -c 'list -r \[--refresh\]`, `bridge --refresh`, `nav`' README.md` prints `2`.

- [ ] **Step 3:** Commit `docs(readme): name all three writers on the remote.list row (#323)`.
