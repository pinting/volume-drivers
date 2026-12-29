// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ntfs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/fs"
)

const signature = "NTFS    "

var le = binary.LittleEndian

// NTFS is NTFS, created using mkntfs and ntfscp from ntfs-3g and checked using ntfsfix. Files are
// read using 7-Zip, which has an implementation of NTFS that's independent of ntfs-3g.
type NTFS struct{}

func init() {
	fs.Register(NTFS{})
}

func (NTFS) Name() string {
	return "ntfs"
}

func (NTFS) Windows() string {
	return "NTFS"
}

func (NTFS) DriverName() string {
	return ""
}

func (NTFS) Caps() fs.Caps {
	return fs.Caps{
		Journaled:    true,
		ACLs:         true,
		Streams:      true,
		Sparse:       true,
		HostFiles:    true,
		PagingFiles:  true,
		Trim:         true,
		SplitReplace: true,
	}
}

func (NTFS) Mkfs(img string, size int64, label string, sector int, files image.Files) error {
	if err := image.CreateSparse(img, size); err != nil {
		return err
	}

	if _, err := hostexec.Must(nil, "mkntfs", "-F", "-Q", "-q", "-s", strconv.Itoa(sector), "-L", label, img); err != nil {
		return err
	}

	for name, data := range files {
		if err := putFile(img, name, data); err != nil {
			return err
		}
	}

	return nil
}

func putFile(img, name string, data []byte) error {
	source := img + ".src"

	defer os.Remove(source)

	if err := os.WriteFile(source, data, 0o644); err != nil {
		return err
	}

	_, err := hostexec.Must(nil, "ntfscp", "-f", img, source, name)

	return err
}

func (NTFS) Check(img string) (bool, string, error) {
	r, err := hostexec.Run(nil, 0, "ntfsfix", "-n", img)

	if err != nil {
		return false, "", err
	}

	out := r.Output()

	return r.Code == 0 && !strings.Contains(strings.ToLower(out), "corrupt"), out, nil
}

func (NTFS) ReadFiles(img, work string) (image.Tree, error) {
	out, err := os.MkdirTemp(work, "ntfsx-")

	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(out)

	source, err := convertTo512(img)

	if err != nil {
		return nil, err
	}

	if source != img {
		defer os.Remove(source)
	}

	r, err := hostexec.Run(nil, 0, "7z", "x", "-y", "-snl", "-o"+out, source)

	if err != nil {
		return nil, err
	}

	if r.Code != 0 {
		return nil, fmt.Errorf("7z couldn't extract %s: %s", img, report.Tail(r.Output(), 1500))
	}

	if err := removeSystemFiles(out); err != nil {
		return nil, err
	}

	return image.ReadTree(out)
}

// removeSystemFiles deletes the files that belong to NTFS itself, which 7-Zip extracts as [SYSTEM]
// and with names starting with $, and those created by Windows.
func removeSystemFiles(dir string) error {
	entries, err := os.ReadDir(dir)

	if err != nil {
		return err
	}

	for _, entry := range entries {
		name := entry.Name()

		if !strings.HasPrefix(name, "$") && !strings.HasPrefix(name, "[") && name != "System Volume Information" {
			continue
		}

		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}

	return nil
}

// convertTo512 returns a copy of an image with large sectors that 7-Zip can read, as it only
// supports 512-byte ones. The boot sector of the copy describes the same layout in units of 512
// bytes. Everything else in NTFS uses clusters or bytes, and fixups are always for 512 bytes. If
// the image already uses 512-byte sectors it's returned unchanged.
func convertTo512(img string) (string, error) {
	boot, err := image.ReadAt(img, 0, 512)

	if err != nil {
		return "", err
	}

	if string(boot[3:11]) != signature {
		return "", fmt.Errorf("%s: no NTFS boot sector", img)
	}

	factor := int(le.Uint16(boot[11:])) / 512

	if factor == 1 {
		return img, nil
	}

	le.PutUint16(boot[11:], 512)

	boot[13] = encodeClusterSize(decodeClusterSize(boot[13]) * factor)

	le.PutUint64(boot[40:], le.Uint64(boot[40:])*uint64(factor)) // number of sectors in the volume

	converted := img + ".512"

	if _, err := hostexec.Must(nil, "cp", "--reflink=auto", "--sparse=always", img, converted); err != nil {
		return "", err
	}

	return converted, image.WriteAt(converted, 0, boot)
}

// decodeClusterSize returns the number of sectors per cluster. Values above 0x80 in the boot sector
// are the negative of its logarithm.
func decodeClusterSize(b byte) int {
	if b > 0x80 {
		return 1 << (256 - int(b))
	}

	return int(b)
}

func encodeClusterSize(sectors int) byte {
	if sectors <= 0x80 {
		return byte(sectors)
	}

	return byte(256 - bits.TrailingZeros(uint(sectors)))
}

func (NTFS) VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error {
	boot, err := read(0, int64(sector))

	if err != nil {
		return err
	}

	if string(boot[3:11]) != signature {
		return errors.New("no NTFS boot sector at the start")
	}

	// NTFS has a copy of the boot sector in the last sector of the volume.
	backup, err := read(size-int64(sector), int64(sector))

	if err != nil {
		return err
	}

	if !bytes.Equal(backup[:512], boot[:512]) {
		return errors.New("the backup boot sector in the volume's last sector isn't the boot sector")
	}

	return nil
}

const ntfsLogResize = "CHKDSK is adjusting the size of the log file."

var ntfsChkdskNormal = []*regexp.Regexp{
	regexp.MustCompile(`^The specified object was not found\.$`),
	// there's no VSS on our volumes
	regexp.MustCompile(`^The shadow copy provider had an unexpected error while trying to process the specified operation\.$`),
	regexp.MustCompile(`^Stage \d: Examining (basic file system structure|file name linkage|security descriptors) \.\.\.$`),
	regexp.MustCompile(`^\d+ (file records|large file records|bad file records|index entries|unindexed files|reparse records|data files) (processed|scanned|recovered to lost and found)\.$`),
	regexp.MustCompile(`^(File|Index|Security descriptor) verification completed\.$`),
	regexp.MustCompile(`^\d+ (unindexed files recovered to (lost and found|original directory))\.$`),
	regexp.MustCompile(regexp.QuoteMeta(ntfsLogResize)),
	regexp.MustCompile(`^Windows has checked the file system and found problems\.$`),
	regexp.MustCompile(`^Please run chkdsk /scan to find the problems and queue them for repair\.$`),
	regexp.MustCompile(`^\d+ KB (total disk space|in \d+ files|in \d+ indexes|in bad sectors|in use by the system|occupied by the log file|available on disk)\.$`),
	regexp.MustCompile(`^\d+ bytes in each allocation unit\.$`),
	regexp.MustCompile(`^\d+ (total )?allocation units (on disk|available on disk)\.$`),
}

// ToleratesChkdsk allows for mkntfs (ntfs-3g) creating a $LogFile that's smaller than Windows would
// like. A read-only chkdsk reports as a problem that it would resize this. We only accept it if all
// other lines are normal ones.
func (NTFS) ToleratesChkdsk(out string) (bool, string) {
	if !strings.Contains(out, ntfsLogResize) || !strings.Contains(out, "CHKDSK_RC=3") {
		return false, ""
	}

	var odd []string

	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" && !fs.IsNormalChkdskLine(line, ntfsChkdskNormal) {
			odd = append(odd, line)
		}
	}

	if len(odd) > 0 {
		return false, fmt.Sprintf("unexpected lines: %q", odd[:min(len(odd), 10)])
	}

	return true, "only the $LogFile size differs (an ntfs-3g-made volume); accepted"
}
