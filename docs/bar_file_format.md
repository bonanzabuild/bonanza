# The Bonanza Archive (BAR) file format

A Bonanza Archive (BAR) is a file that contains a single object, and all
objects that are reachable from it. Archives can be used to create
backups of data in storage, or to copy data between clusters. Package
[`pkg/storage/object/bar`](../pkg/storage/object/bar) can read and write
them.

The file format has the following properties:

- **It is canonical.** The contents of an archive are fully determined
  by the reference of its root object. Two archives having the same root
  are identical.
- **It permits random access.** Objects can be located by performing a
  binary search on an index. This is necessary, because
  `bonanza.storage.dag.Uploader` lets the server decide in which order
  objects are transmitted.
- **It can be created using a bounded amount of memory for object
  contents**, while downloading objects in parallel. The set of
  references of objects that have been written does need to be tracked.

## Layout

All integers are unsigned and stored little endian. There is no padding
between any of the parts of the file.

| Part | Size in bytes |
| --- | --- |
| Header | 56 |
| Objects | Sum of the sizes of all objects |
| Index | `index_entry_count` × 48 |

The sizes of the header and index entries listed in this document apply
to reference format `SHA256_V1`, whose references are 40 bytes in size.

### Header

| Field | Offset | Size | Description |
| --- | --- | --- | --- |
| `magic` | 0 | 4 | The string `BAR`, followed by version number `01` |
| `reference_format` | 4 | 4 | Value of `bonanza.storage.object.ReferenceFormat.Value` |
| `index_entry_count` | 8 | 8 | Number of entries in the index |
| `root` | 16 | 40 | Reference of the root object |

Writers should write the header last, after all other data has been
synchronized to disk. This prevents files that were only written
partially from being recognized as archives.

### Objects

The contents of all objects are stored back to back, starting directly
after the header. The contents of an object consist of its outgoing
references and payload, exactly as they are in storage. Encoded payloads
(e.g., ones that are encrypted) are not decoded.

Every object that is reachable from the root must be stored exactly
once. No other objects may be present. Objects are identified by their
full reference, including their height, degree and maximum total parents
size. If the same data is referenced both as a leaf and as a parent, it
is stored twice.

Objects are stored in the order in which they are placed by calling
`visit(root)`:

```
visit(object):
    for each child of object, ordered by CompareByHeight():
        if child has not been placed:
            visit(child)
    place object directly after the previous one
```

`CompareByHeight()` orders references by the following properties:

1. Height.
2. Maximum total size of the parents along any path, including the
   object itself.
3. The reference in binary form.

This means that objects are always stored after all of their children,
and that the root is stored last. As leaves have the lowest height, all
leaves of an object that have not been placed yet are stored
consecutively.

This order does not prevent objects from being downloaded in parallel. As
references contain the size of the object, the offsets of all leaves of
an object are known once the contents of the object itself are. Leaves
can then be written in any order. Only the offsets need to be assigned
sequentially, for which the contents of parents are needed.

### Index

The index contains one entry for every object, except for the root.
Entries are sorted by the binary form of the reference:

| Field | Offset | Size | Description |
| --- | --- | --- | --- |
| `reference` | 0 | 40 | Reference of the object |
| `offset` | 40 | 8 | Offset of the object's contents, relative to the start of the file |

The offset at which the index starts is not stored. It is equal to the
size of the file, minus `index_entry_count` × 48.

The root does not need to be part of the index, as its reference is
stored in the header, and it always ends where the index starts. If the
root does not have any outgoing references, the index is empty.

## Reading archives

When opening an archive, readers should read the root object and validate
its contents against the reference in the header. As the position of the
root depends on the size of the file, this detects archives that are
truncated or have trailing data.

There are no checksums, as references contain a hash of the object.
Readers must validate the contents of every object against its
reference. Corruption of the header or index can then only cause objects
to be reported as missing or corrupted.

## Root objects

The file format does not place any restrictions on the root object.
However, it is recommended that its payload is a
`bonanza.model.core.TopLevelAny`, to which no encoding is applied. As
this message contains the type of the value stored inside of it, tools
can determine what kind of data an archive contains without needing any
additional information.

The following types of root objects are currently used:

| Message | Created by | Contents |
| --- | --- | --- |
| [`bonanza.model.archive.Manifest`](../pkg/proto/model/archive/archive.pr) | `bonanza_bazel export-archive` | Backups, as described below |
| [`bonanza.model.evaluation.graphanalysis.RecordingArchiveManifest`](../pkg/proto/model/evaluation/graphanalysis/graphanalysis.pr) | `bonanza_bazel record-build-graphs` | Recordings of [build graphs](build_graph_recordings.md) |

## Backups

In the case of backups, the `TopLevelAny` in the root object contains a
[`bonanza.model.archive.Manifest`](../pkg/proto/model/archive/archive.pr).
The manifest lists the tags and roots of DAGs that are part of the
backup. As it is a single object, it is limited to 2 MiB in size, and
65,535 distinct roots.

Signatures of tags don't cover the instance name. Backups can therefore
be restored into a different namespace, without having access to the
private key that was used to sign the tags.

The manifest only contains plain references. The parameters that are
needed to decode the roots are not stored, as storage is not aware of
them. For objects referenced by tags, they are derived from the same
message as the hash in the tag's key. Keys used to encrypt objects are
not part of the backup either, and need to be backed up separately.

### Using `bonanza_bazel`

`bonanza_bazel export-archive` copies data from storage to an archive,
while `bonanza_bazel import-archive` does the opposite. Both use the same
`--remote_cache` and `--remote_instance_name` flags as builds, including
ones that are specified in `.bazelrc` files. They can also be run outside
of a workspace.

DAGs to export need to be listed explicitly, as storage does not provide
any way to enumerate objects and tags:

```sh
bonanza_bazel export-archive \
    --root="${reference}" \
    --tag="${signature_public_key}:${key_hash}" \
    output.bar
bonanza_bazel import-archive output.bar
```
