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
- `Table2.InsertPersist`, `Table2.DeletePersist` and `Table2.ModifyPersist`
  copy only the nodes on the path and share the values between versions.
  `ModifyPersist` returns `(*Table2[T], value, exists)`, a breaking change
  compared to `Table.ModifyPersist`, and returns the receiver for `OpKeep`
  without copying anything.
- **Values are never cloned implicitly by `Table2`**, unlike `Table`, whose
  persistent methods and `Union` clone values with a `Clone` method. The
  callbacks of `ModifyPersist` and `Txn.Modify` get the stored value
  itself, shared with older versions; `Union`, `UnionPersist` and
  `Txn.Union` share the values of the other table. If the value type contains pointers, slices or maps,
  don't change it in place; return a new value, e.g. `old.Clone()` with
  the change applied. A callback migrated from `Table` that changes the old
  value in place would now change older versions as well and race with
  their readers. `Table2.Clone` still uses a `Clone` method for its deep
  copy.
- `Table2.Txn` starts a transaction (`bart.Txn`): `Insert`, `Delete` and
  `Modify` on a private copy that copies each node at most once, reads with
  `Get`, `Lookup`, `LookupPrefix`, `LookupPrefixLPM`, `Contains` and `Size`
  on the current state, and `Commit`
  returns the new table. The original table stays unchanged, the
  transaction panics after `Commit`. Meant for batches of updates, e.g. a
  BGP session reset, published with an `atomic.Pointer`.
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
