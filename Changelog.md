## [Unreleased]

### Added

- `bart.Table2` (work in progress), the successor candidate of `bart.Table`:
  BART with internal path compression. Long common paths, e.g. IPv6 host
  routes or IPv4-mapped IPv6 prefixes, no longer create chains of nodes.
- `Table2.Modify` has a new callback signature, a breaking change compared
  to `Table.Modify`: the callback returns `(value, bart.Op)` with `OpKeep`,
  `OpStore` or `OpDelete` instead of `(value, del bool)`, and `Modify`
  returns the value and existence after the operation. `OpKeep` also
  covers "leave an existing prefix unchanged", which the delete flag
  couldn't express.
- `Table2.Fprint` uses a new format: a header per IP version with the
  prefix count, values after an arrow. `Table2` has no `MarshalText` and
  no `MarshalJSON`.

### Deprecated

- `bart.Fast` is deprecated and now a generic type alias for `bart.Table`.
  Normally, existing code keeps compiling. The alias will be removed in a future release.
  With Go 1.26 or later, `go fix ./...` replaces `bart.Fast` with `bart.Table`
  automatically, see the README section "Migrating from `bart.Fast`".

### Changed

- All tables now use a rank cache in the sparse arrays of their nodes, so that
  finding a child or a prefix in a node needs one popcount instead of four.
  This replaces the per-node cache of `bart.Fast`.
- Each trie node grows by up to 16 bytes.

### Removed

- The 256-byte child rank cache of `bart.Fast` and its separate node type.
  These were internal, no public API is affected apart from the deprecation
  above.
