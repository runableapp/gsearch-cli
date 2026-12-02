# FSearch Database File Format

This document describes the binary file format used by FSearch to store its file index database (major version 6).

## File Location

The database file is stored at: `~/.local/share/fsearch/fsearch.db`

## File Format Overview

The database file is a binary format with the following structure. All multi-byte integers are little-endian.

### Header

```
Offset  Size  Type     Description
------  ----  ----     -----------
0       4     char[]   Magic number: "FSDB"
4       1     uint8    Major version (currently 6)
5       1     uint8    Minor version (currently 0)
6       1     uint8    Endianness (1 = little-endian)
```

### Database Metadata

```
Size  Type     Description
----  ----     -----------
8     uint64   Index flags (bitmask of indexed properties)
8     uint64   Fast-sort flags (which sort indices are present)
4     uint32   Number of includes
...            Include records (see below)
4     uint32   Number of excludes
...            Exclude records (see below)
1     uint8    Exclude hidden files/folders
4     uint32   Number of folders
4     uint32   Number of files
8     uint64   Folder block size (in bytes)
8     uint64   File block size (in bytes)
16    bytes    MD5 checksum of metadata up through block sizes
```

### Include Record

```
Size  Type     Description
----  ----     -----------
4     uint32   Record type (currently 0)
4     uint32   Path length
N     char[]   Path
1     uint8    one_file_system
1     uint8    is_active
1     uint8    is_monitored
1     uint8    scan_after_launch
8     int64    last_scan_time
4     uint32   last_scan_duration
8     int64    rescan_after
4     uint32   last_error_code
4     uint32   last_scanned_folder_count
4     uint32   last_scanned_file_count
1     uint8    last_scan_reason
```

### Exclude Record

```
Size  Type     Description
----  ----     -----------
4     uint32   Record type (currently 0)
1     uint8    Exclude type
1     uint8    Match scope
1     uint8    Target
4     uint32   Pattern length
N     char[]   Pattern
1     uint8    is_active
```

### Index Flags

- `NAME` (1 << 0)
- `PATH` (1 << 1)
- `SIZE` (1 << 2)
- `MODIFICATION_TIME` (1 << 3)
- `ACCESS_TIME` (1 << 4)
- `CREATION_TIME` (1 << 5)
- `STATUS_CHANGE_TIME` (1 << 6)
- `EXTENSION` (1 << 10)

Default indexed properties: name, path, size, modification time.

### Folder / File Blocks

Folders and files use the same per-entry layout (folders no longer have a separate `db_index` field):

```
Size  Type     Description
----  ----     -----------
2     uint16   Name offset (delta compression)
2     uint16   Name length (new characters)
N     char[]   Name characters
8     int64    Size (if SIZE flag set)
8     int64    Modification time (if MODIFICATION_TIME flag set)
4     uint32   Parent folder index
```

**Name compression**: names are delta-compressed against the previous entry:
1. Truncate the previous name at `name_offset`
2. Append the new `name_len` characters

Root include folders store their full path as the name (e.g. `/home/user`) and use a self-referencing parent index. Child folders/files store only their basename.

### Sorted Arrays

After the file block:

```
Size  Type     Description
----  ----     -----------
4     uint32   Number of sorted arrays
```

For each sorted array:

```
Size  Type     Description
----  ----     -----------
4     uint32   Array ID (sort property)
4*N   uint32[] Folder indices
4*M   uint32[] File indices
```

## Notes

- Parent indices reference the folder's index in the name-sorted array
- Root folders have `parent_idx == idx` (self-reference)
- The MD5 checksum covers header through block sizes (not the entry blocks themselves)
- Temporary files (`.tmp`) are used during saves for atomic updates
