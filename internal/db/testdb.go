package db

import (
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"time"
)

// CreateTestDatabase creates a test database file with sample data in FSearch DB v6 format.
func CreateTestDatabase(filePath string) error {
	file, err := os.Create(filePath)
	if err != nil {
		return fmt.Errorf("failed to create test database file: %w", err)
	}
	defer file.Close()

	writer := &testDBWriter{file: file, seeker: file}
	testData := createTestData()
	indexFlags := IndexFlagName | IndexFlagPath | IndexFlagSize | IndexFlagModificationTime
	fastSortFlags := uint64(indexFlags | IndexFlagExtension)

	checksum := md5.New()
	writer.checksum = checksum

	if err := writer.writeHeader(); err != nil {
		return err
	}

	if err := writer.writeUint64(uint64(indexFlags)); err != nil {
		return err
	}
	if err := writer.writeUint64(fastSortFlags); err != nil {
		return err
	}

	// One include pointing at the test root
	if err := writer.writeUint32(1); err != nil { // num includes
		return err
	}
	if err := writer.writeInclude("/home/user", true); err != nil {
		return err
	}

	// No excludes, exclude_hidden=0
	if err := writer.writeUint32(0); err != nil {
		return err
	}
	if err := writer.writeUint8(0); err != nil {
		return err
	}

	if err := writer.writeUint32(uint32(len(testData.folders))); err != nil {
		return err
	}
	if err := writer.writeUint32(uint32(len(testData.files))); err != nil {
		return err
	}

	// Stop hashing before block-size placeholders and checksum slot (matches fsearch)
	writer.checksum = nil

	folderBlockSizeOffset, err := writer.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if err := writer.writeUint64(0); err != nil {
		return err
	}
	fileBlockSizeOffset, err := writer.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if err := writer.writeUint64(0); err != nil {
		return err
	}

	checksumOffset, err := writer.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err := writer.file.Write(make([]byte, ChecksumSize)); err != nil {
		return err
	}

	folderBlockStart, err := writer.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if err := writer.writeFolders(testData.folders, indexFlags); err != nil {
		return err
	}
	folderBlockEnd, err := writer.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	folderBlockSize := uint64(folderBlockEnd - folderBlockStart)

	fileBlockStart, err := writer.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if err := writer.writeFiles(testData.files, indexFlags); err != nil {
		return err
	}
	fileBlockEnd, err := writer.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	fileBlockSize := uint64(fileBlockEnd - fileBlockStart)

	if err := writer.writeUint32(0); err != nil { // num sorted arrays
		return err
	}

	// Patch block sizes and include them in the checksum, then write digest
	writer.checksum = checksum
	if _, err := writer.seeker.Seek(folderBlockSizeOffset, io.SeekStart); err != nil {
		return err
	}
	if err := writer.writeUint64(folderBlockSize); err != nil {
		return err
	}
	if _, err := writer.seeker.Seek(fileBlockSizeOffset, io.SeekStart); err != nil {
		return err
	}
	if err := writer.writeUint64(fileBlockSize); err != nil {
		return err
	}

	writer.checksum = nil
	if _, err := writer.seeker.Seek(checksumOffset, io.SeekStart); err != nil {
		return err
	}
	if _, err := writer.file.Write(checksum.Sum(nil)); err != nil {
		return err
	}

	return nil
}

type testDBWriter struct {
	file     io.Writer
	seeker   io.Seeker
	checksum io.Writer
}

func (w *testDBWriter) write(p []byte) error {
	if _, err := w.file.Write(p); err != nil {
		return err
	}
	if w.checksum != nil {
		if _, err := w.checksum.Write(p); err != nil {
			return err
		}
	}
	return nil
}

func (w *testDBWriter) writeHeader() error {
	if err := w.write([]byte(MagicNumber)); err != nil {
		return err
	}
	if err := w.writeUint8(MajorVersion); err != nil {
		return err
	}
	if err := w.writeUint8(MinorVersion); err != nil {
		return err
	}
	return w.writeUint8(1) // little-endian
}

func (w *testDBWriter) writeInclude(path string, active bool) error {
	if err := w.writeUint32(0); err != nil { // type
		return err
	}
	if err := w.writeLengthPrefixedString(path); err != nil {
		return err
	}
	fields := []uint8{1, 0, 0, 0} // one_file_system, is_active, is_monitored, scan_after_launch
	if active {
		fields[1] = 1
	}
	for _, f := range fields {
		if err := w.writeUint8(f); err != nil {
			return err
		}
	}
	if err := w.writeInt64(0); err != nil { // last_scan_time
		return err
	}
	if err := w.writeUint32(0); err != nil { // last_scan_duration
		return err
	}
	if err := w.writeInt64(0); err != nil { // rescan_after
		return err
	}
	if err := w.writeUint32(0); err != nil { // last_error_code
		return err
	}
	if err := w.writeUint32(0); err != nil { // last_scanned_folder_count
		return err
	}
	if err := w.writeUint32(0); err != nil { // last_scanned_file_count
		return err
	}
	return w.writeUint8(0) // last_scan_reason
}

func (w *testDBWriter) writeFolders(folders []testFolder, indexFlags IndexFlags) error {
	previousName := ""
	for i, folder := range folders {
		if err := w.writeDeltaName(folder.name, previousName); err != nil {
			return err
		}
		previousName = folder.name

		if indexFlags&IndexFlagSize != 0 {
			if err := w.writeInt64(folder.size); err != nil {
				return err
			}
		}
		if indexFlags&IndexFlagModificationTime != 0 {
			if err := w.writeInt64(folder.mtime.Unix()); err != nil {
				return err
			}
		}
		parentIdx := folder.parentIdx
		if parentIdx == uint32(i) {
			parentIdx = uint32(i)
		}
		if err := w.writeUint32(parentIdx); err != nil {
			return err
		}
	}
	return nil
}

func (w *testDBWriter) writeFiles(files []testFile, indexFlags IndexFlags) error {
	previousName := ""
	for _, file := range files {
		if err := w.writeDeltaName(file.name, previousName); err != nil {
			return err
		}
		previousName = file.name

		if indexFlags&IndexFlagSize != 0 {
			if err := w.writeInt64(file.size); err != nil {
				return err
			}
		}
		if indexFlags&IndexFlagModificationTime != 0 {
			if err := w.writeInt64(file.mtime.Unix()); err != nil {
				return err
			}
		}
		if err := w.writeUint32(file.parentIdx); err != nil {
			return err
		}
	}
	return nil
}

func (w *testDBWriter) writeDeltaName(name, previousName string) error {
	nameOffset := uint16(0)
	minLen := len(name)
	if len(previousName) < minLen {
		minLen = len(previousName)
	}
	for i := 0; i < minLen; i++ {
		if name[i] != previousName[i] {
			break
		}
		nameOffset++
	}

	nameLen := uint16(len(name) - int(nameOffset))
	if err := w.writeUint16(nameOffset); err != nil {
		return err
	}
	if err := w.writeUint16(nameLen); err != nil {
		return err
	}
	if nameLen > 0 {
		return w.write([]byte(name[nameOffset:]))
	}
	return nil
}

func (w *testDBWriter) writeLengthPrefixedString(s string) error {
	if err := w.writeUint32(uint32(len(s))); err != nil {
		return err
	}
	if len(s) == 0 {
		return nil
	}
	return w.write([]byte(s))
}

func (w *testDBWriter) writeUint8(v uint8) error {
	return w.write([]byte{v})
}

func (w *testDBWriter) writeUint16(v uint16) error {
	var buf [2]byte
	binary.LittleEndian.PutUint16(buf[:], v)
	return w.write(buf[:])
}

func (w *testDBWriter) writeUint32(v uint32) error {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], v)
	return w.write(buf[:])
}

func (w *testDBWriter) writeUint64(v uint64) error {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], v)
	return w.write(buf[:])
}

func (w *testDBWriter) writeInt64(v int64) error {
	return w.writeUint64(uint64(v))
}

type testData struct {
	folders []testFolder
	files   []testFile
}

type testFolder struct {
	name      string
	size      int64
	mtime     time.Time
	parentIdx uint32
}

type testFile struct {
	name      string
	size      int64
	mtime     time.Time
	parentIdx uint32
}

func createTestData() testData {
	now := time.Now()

	// Hierarchy matching FSearch v6 style (root include stores full path):
	// 0: /home/user (root)
	// 1: Documents
	// 2: Downloads
	// 3: projects
	// 4: notes (under Documents)
	folders := []testFolder{
		{name: "/home/user", size: 0, mtime: now, parentIdx: 0},
		{name: "Documents", size: 0, mtime: now, parentIdx: 0},
		{name: "Downloads", size: 0, mtime: now, parentIdx: 0},
		{name: "projects", size: 0, mtime: now, parentIdx: 0},
		{name: "notes", size: 0, mtime: now, parentIdx: 1},
	}

	files := []testFile{
		{name: "test.txt", size: 1024, mtime: now, parentIdx: 1},
		{name: "readme.txt", size: 2048, mtime: now, parentIdx: 1},
		{name: "document.pdf", size: 4096, mtime: now, parentIdx: 1},
		{name: "test.go", size: 8192, mtime: now, parentIdx: 3},
		{name: "file.zip", size: 16384, mtime: now, parentIdx: 2},
	}

	return testData{
		folders: folders,
		files:   files,
	}
}
