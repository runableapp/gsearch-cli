package db

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	MagicNumber       = "FSDB"
	MajorVersion      = 6
	MinorVersion      = 0
	ChecksumSize      = 16
	MaxPathStringSize = 4 * 4096 // PATH_MAX * 4, matches fsearch
)

// IndexFlags represents which metadata fields are indexed
type IndexFlags uint64

const (
	IndexFlagName             IndexFlags = 1 << 0
	IndexFlagPath             IndexFlags = 1 << 1
	IndexFlagSize             IndexFlags = 1 << 2
	IndexFlagModificationTime IndexFlags = 1 << 3
	IndexFlagAccessTime       IndexFlags = 1 << 4
	IndexFlagCreationTime     IndexFlags = 1 << 5
	IndexFlagStatusChangeTime IndexFlags = 1 << 6
	IndexFlagExtension        IndexFlags = 1 << 10
)

// EntryType represents the type of database entry
type EntryType uint8

const (
	EntryTypeNone   EntryType = 0
	EntryTypeFolder EntryType = 1
	EntryTypeFile   EntryType = 2
)

// Entry represents a file or folder entry in the database
type Entry struct {
	Name   string
	Size   int64
	MTime  time.Time
	Parent *Folder
	Index  uint32
	Type   EntryType
}

// Folder represents a folder entry with additional metadata
type Folder struct {
	Entry
	DBIndex    uint32
	NumFiles   uint32
	NumFolders uint32
}

// Database represents the loaded FSearch database
type Database struct {
	IndexFlags   IndexFlags
	Folders      []*Folder
	Files        []*Entry
	SortedArrays map[uint32]*SortedArray
	metadata     metadata
	pathCache    sync.Map // map[*Entry]string - caches computed paths for performance
}

// SortedArray contains pre-sorted indices for efficient searching
type SortedArray struct {
	ID      uint32
	Folders []uint32 // Indices into Folders array
	Files   []uint32 // Indices into Files array
}

// Load opens and reads an FSearch database file
func Load(filePath string) (*Database, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database file: %w", err)
	}
	defer file.Close()

	db := &Database{
		SortedArrays: make(map[uint32]*SortedArray),
	}

	// Read and verify header
	if err := db.readHeader(file); err != nil {
		return nil, err
	}

	// Read metadata (flags, includes/excludes, counts, block sizes, checksum)
	if err := db.readMetadata(file); err != nil {
		return nil, err
	}

	// Pre-allocate folders
	db.Folders = make([]*Folder, db.metadata.numFolders)
	for i := uint32(0); i < db.metadata.numFolders; i++ {
		db.Folders[i] = &Folder{
			Entry: Entry{
				Index: i,
				Type:  EntryTypeFolder,
			},
		}
	}

	// Load folders
	if err := db.loadFolders(file); err != nil {
		return nil, err
	}

	// Load files
	if err := db.loadFiles(file); err != nil {
		return nil, err
	}

	// Load sorted arrays
	if err := db.loadSortedArrays(file); err != nil {
		return nil, err
	}

	return db, nil
}

type metadata struct {
	indexFlags      IndexFlags
	fastSortFlags   uint64
	numFolders      uint32
	numFiles        uint32
	folderBlockSize uint64
	fileBlockSize   uint64
}

func (db *Database) readHeader(r io.Reader) error {
	magic := make([]byte, 4)
	if _, err := io.ReadFull(r, magic); err != nil {
		return fmt.Errorf("failed to read magic number: %w", err)
	}

	if string(magic) != MagicNumber {
		return fmt.Errorf("invalid magic number: got %q, expected %q", string(magic), MagicNumber)
	}

	var majorVer, minorVer uint8
	if err := binary.Read(r, binary.LittleEndian, &majorVer); err != nil {
		return fmt.Errorf("failed to read major version: %w", err)
	}
	if majorVer != MajorVersion {
		return fmt.Errorf("unsupported major version: got %d, expected %d", majorVer, MajorVersion)
	}

	if err := binary.Read(r, binary.LittleEndian, &minorVer); err != nil {
		return fmt.Errorf("failed to read minor version: %w", err)
	}
	if minorVer > MinorVersion {
		return fmt.Errorf("unsupported minor version: got %d, expected <= %d", minorVer, MinorVersion)
	}

	var isLittleEndian uint8
	if err := binary.Read(r, binary.LittleEndian, &isLittleEndian); err != nil {
		return fmt.Errorf("failed to read endianness flag: %w", err)
	}
	if isLittleEndian != 1 {
		return fmt.Errorf("unsupported endianness: got %d, expected little-endian (1)", isLittleEndian)
	}

	return nil
}

func (db *Database) readMetadata(r io.Reader) error {
	var meta metadata

	if err := binary.Read(r, binary.LittleEndian, &meta.indexFlags); err != nil {
		return fmt.Errorf("failed to read index flags: %w", err)
	}

	if err := binary.Read(r, binary.LittleEndian, &meta.fastSortFlags); err != nil {
		return fmt.Errorf("failed to read fast sort flags: %w", err)
	}

	// Skip includes (needed only to advance the file pointer)
	if err := skipIncludes(r); err != nil {
		return err
	}

	// Skip excludes
	if err := skipExcludes(r); err != nil {
		return err
	}

	if err := binary.Read(r, binary.LittleEndian, &meta.numFolders); err != nil {
		return fmt.Errorf("failed to read number of folders: %w", err)
	}

	if err := binary.Read(r, binary.LittleEndian, &meta.numFiles); err != nil {
		return fmt.Errorf("failed to read number of files: %w", err)
	}

	if err := binary.Read(r, binary.LittleEndian, &meta.folderBlockSize); err != nil {
		return fmt.Errorf("failed to read folder block size: %w", err)
	}

	if err := binary.Read(r, binary.LittleEndian, &meta.fileBlockSize); err != nil {
		return fmt.Errorf("failed to read file block size: %w", err)
	}

	// Skip MD5 checksum of metadata (16 bytes)
	checksum := make([]byte, ChecksumSize)
	if _, err := io.ReadFull(r, checksum); err != nil {
		return fmt.Errorf("failed to read checksum: %w", err)
	}

	db.IndexFlags = meta.indexFlags
	db.metadata = meta

	return nil
}

func skipIncludes(r io.Reader) error {
	var numIncludes uint32
	if err := binary.Read(r, binary.LittleEndian, &numIncludes); err != nil {
		return fmt.Errorf("failed to read number of includes: %w", err)
	}

	for i := uint32(0); i < numIncludes; i++ {
		var includeType uint32
		if err := binary.Read(r, binary.LittleEndian, &includeType); err != nil {
			return fmt.Errorf("failed to read include type: %w", err)
		}
		if _, err := readLengthPrefixedString(r); err != nil {
			return fmt.Errorf("failed to read include path: %w", err)
		}
		// one_file_system, is_active, is_monitored, scan_after_launch
		if _, err := io.CopyN(io.Discard, r, 4); err != nil {
			return fmt.Errorf("failed to skip include flags: %w", err)
		}
		// last_scan_time (int64), last_scan_duration (uint32), rescan_after (int64)
		if _, err := io.CopyN(io.Discard, r, 8+4+8); err != nil {
			return fmt.Errorf("failed to skip include scan timing: %w", err)
		}
		// last_error_code, last_scanned_folder_count, last_scanned_file_count (uint32 each)
		if _, err := io.CopyN(io.Discard, r, 12); err != nil {
			return fmt.Errorf("failed to skip include scan counts: %w", err)
		}
		// last_scan_reason (uint8)
		if _, err := io.CopyN(io.Discard, r, 1); err != nil {
			return fmt.Errorf("failed to skip include scan reason: %w", err)
		}
	}
	return nil
}

func skipExcludes(r io.Reader) error {
	var numExcludes uint32
	if err := binary.Read(r, binary.LittleEndian, &numExcludes); err != nil {
		return fmt.Errorf("failed to read number of excludes: %w", err)
	}

	for i := uint32(0); i < numExcludes; i++ {
		var recordType uint32
		if err := binary.Read(r, binary.LittleEndian, &recordType); err != nil {
			return fmt.Errorf("failed to read exclude record type: %w", err)
		}
		// exclude_type, scope, target
		if _, err := io.CopyN(io.Discard, r, 3); err != nil {
			return fmt.Errorf("failed to skip exclude type fields: %w", err)
		}
		if _, err := readLengthPrefixedString(r); err != nil {
			return fmt.Errorf("failed to read exclude pattern: %w", err)
		}
		// is_active
		if _, err := io.CopyN(io.Discard, r, 1); err != nil {
			return fmt.Errorf("failed to skip exclude is_active: %w", err)
		}
	}

	// exclude_hidden
	if _, err := io.CopyN(io.Discard, r, 1); err != nil {
		return fmt.Errorf("failed to skip exclude_hidden: %w", err)
	}
	return nil
}

func readLengthPrefixedString(r io.Reader) (string, error) {
	var length uint32
	if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
		return "", err
	}
	if length > MaxPathStringSize {
		return "", fmt.Errorf("string length %d exceeds maximum %d", length, MaxPathStringSize)
	}
	if length == 0 {
		return "", nil
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func (db *Database) loadFolders(r io.Reader) error {
	folderBlock := make([]byte, db.metadata.folderBlockSize)
	if _, err := io.ReadFull(r, folderBlock); err != nil {
		return fmt.Errorf("failed to read folder block: %w", err)
	}

	offset := 0
	previousName := ""

	for i := uint32(0); i < db.metadata.numFolders; i++ {
		folder := db.Folders[i]

		var err error
		previousName, offset, err = db.readDeltaName(folderBlock, offset, previousName)
		if err != nil {
			return fmt.Errorf("failed to read folder name at index %d: %w", i, err)
		}
		folder.Name = previousName

		if db.IndexFlags&IndexFlagSize != 0 {
			if offset+8 > len(folderBlock) {
				return fmt.Errorf("folder block truncated at folder %d (size)", i)
			}
			folder.Size = int64(binary.LittleEndian.Uint64(folderBlock[offset:]))
			offset += 8
		}

		if db.IndexFlags&IndexFlagModificationTime != 0 {
			if offset+8 > len(folderBlock) {
				return fmt.Errorf("folder block truncated at folder %d (mtime)", i)
			}
			mtime := int64(binary.LittleEndian.Uint64(folderBlock[offset:]))
			folder.MTime = time.Unix(mtime, 0)
			offset += 8
		}

		if offset+4 > len(folderBlock) {
			return fmt.Errorf("folder block truncated at folder %d (parent)", i)
		}
		parentIdx := binary.LittleEndian.Uint32(folderBlock[offset:])
		offset += 4

		// Self-reference or UINT32_MAX means no parent (root include)
		if parentIdx != folder.Index && parentIdx != ^uint32(0) && parentIdx < uint32(len(db.Folders)) {
			folder.Parent = db.Folders[parentIdx]
		}
	}

	if offset != len(folderBlock) {
		return fmt.Errorf("folder block size mismatch: read %d bytes, expected %d", offset, len(folderBlock))
	}

	return nil
}

func (db *Database) loadFiles(r io.Reader) error {
	fileBlock := make([]byte, db.metadata.fileBlockSize)
	if _, err := io.ReadFull(r, fileBlock); err != nil {
		return fmt.Errorf("failed to read file block: %w", err)
	}

	db.Files = make([]*Entry, db.metadata.numFiles)
	offset := 0
	previousName := ""

	for i := uint32(0); i < db.metadata.numFiles; i++ {
		entry := &Entry{
			Index: i,
			Type:  EntryTypeFile,
		}

		var err error
		previousName, offset, err = db.readDeltaName(fileBlock, offset, previousName)
		if err != nil {
			return fmt.Errorf("failed to read file name at index %d: %w", i, err)
		}
		entry.Name = previousName

		if db.IndexFlags&IndexFlagSize != 0 {
			if offset+8 > len(fileBlock) {
				return fmt.Errorf("file block truncated at file %d (size)", i)
			}
			entry.Size = int64(binary.LittleEndian.Uint64(fileBlock[offset:]))
			offset += 8
		}

		if db.IndexFlags&IndexFlagModificationTime != 0 {
			if offset+8 > len(fileBlock) {
				return fmt.Errorf("file block truncated at file %d (mtime)", i)
			}
			mtime := int64(binary.LittleEndian.Uint64(fileBlock[offset:]))
			entry.MTime = time.Unix(mtime, 0)
			offset += 8
		}

		if offset+4 > len(fileBlock) {
			return fmt.Errorf("file block truncated at file %d (parent)", i)
		}
		parentIdx := binary.LittleEndian.Uint32(fileBlock[offset:])
		offset += 4

		if parentIdx < uint32(len(db.Folders)) {
			entry.Parent = db.Folders[parentIdx]
		}

		db.Files[i] = entry
	}

	if offset != len(fileBlock) {
		return fmt.Errorf("file block size mismatch: read %d bytes, expected %d", offset, len(fileBlock))
	}

	return nil
}

// readDeltaName reads a delta-compressed name from the block.
// FSearch DB v6 stores name_offset and name_len as uint16.
func (db *Database) readDeltaName(block []byte, offset int, previousName string) (string, int, error) {
	if offset+4 > len(block) {
		return "", offset, fmt.Errorf("block truncated at name header")
	}

	nameOffset := binary.LittleEndian.Uint16(block[offset:])
	nameLen := binary.LittleEndian.Uint16(block[offset+2:])
	offset += 4

	var name string
	if int(nameOffset) < len(previousName) {
		name = previousName[:nameOffset]
	} else {
		name = previousName
	}

	if nameLen > 0 {
		if offset+int(nameLen) > len(block) {
			return "", offset, fmt.Errorf("block truncated at name data")
		}
		name += string(block[offset : offset+int(nameLen)])
		offset += int(nameLen)
	}

	return name, offset, nil
}

func (db *Database) loadSortedArrays(r io.Reader) error {
	var numSortedArrays uint32
	if err := binary.Read(r, binary.LittleEndian, &numSortedArrays); err != nil {
		return fmt.Errorf("failed to read number of sorted arrays: %w", err)
	}

	for i := uint32(0); i < numSortedArrays; i++ {
		var arrayID uint32
		if err := binary.Read(r, binary.LittleEndian, &arrayID); err != nil {
			return fmt.Errorf("failed to read sorted array ID: %w", err)
		}

		folderIndices := make([]uint32, db.metadata.numFolders)
		if err := binary.Read(r, binary.LittleEndian, folderIndices); err != nil {
			return fmt.Errorf("failed to read folder indices for array %d: %w", arrayID, err)
		}

		fileIndices := make([]uint32, db.metadata.numFiles)
		if err := binary.Read(r, binary.LittleEndian, fileIndices); err != nil {
			return fmt.Errorf("failed to read file indices for array %d: %w", arrayID, err)
		}

		db.SortedArrays[arrayID] = &SortedArray{
			ID:      arrayID,
			Folders: folderIndices,
			Files:   fileIndices,
		}
	}

	return nil
}

// GetFullPath returns the full path of an entry by traversing parent folders.
func (e *Entry) GetFullPath() string {
	if e.Parent == nil {
		if e.Name == "" {
			return "/"
		}
		return e.Name
	}

	var builder strings.Builder
	builder.Grow(256)

	components := make([]string, 0, 10)
	components = append(components, e.Name)

	parent := e.Parent
	isRoot := false
	for parent != nil {
		if parent.Name == "" {
			isRoot = true
			break
		}
		components = append(components, parent.Name)
		parent = parent.Parent
	}

	if isRoot {
		builder.WriteByte('/')
	}
	for i := len(components) - 1; i >= 0; i-- {
		if i < len(components)-1 {
			builder.WriteByte('/')
		}
		builder.WriteString(components[i])
	}

	return builder.String()
}

// getFullPathCached returns the full path using the database's path cache.
func (db *Database) getFullPathCached(e *Entry) string {
	if cached, ok := db.pathCache.Load(e); ok {
		return cached.(string)
	}

	if e.Parent == nil {
		var path string
		if e.Name == "" {
			path = "/"
		} else {
			path = e.Name
		}
		db.pathCache.Store(e, path)
		return path
	}

	var parentPath string
	if cached, ok := db.pathCache.Load(e.Parent); ok {
		parentPath = cached.(string)
	} else {
		parentPath = db.getFullPathCached(&e.Parent.Entry)
	}

	var fullPath string
	if parentPath == "/" {
		fullPath = "/" + e.Name
	} else {
		fullPath = parentPath + "/" + e.Name
	}

	db.pathCache.Store(e, fullPath)
	return fullPath
}

// GetFullPath returns the full path of a folder
func (f *Folder) GetFullPath() string {
	return f.Entry.GetFullPath()
}
