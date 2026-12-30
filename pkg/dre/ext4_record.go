package dre

import "github.com/zorrozou/dre/internal/fs/ext4"

// Ext4RecordOptions selects a single previously acquired metadata record.
// IncludeLive is required because allocation is unknown. AllowUnchecked is
// only for volumes without stored inode checksums, never a checksum override.
type Ext4RecordOptions = ext4.RecordOptions

// Ext4RecordReport is a bounded diagnostic, not a recovery candidate.
type Ext4RecordReport = ext4.DetachedRecord

// DecodeExt4Record examines a 1024-byte primary superblock and exactly one
// inode supplied by the caller. It performs no I/O and returns no file data.
// A matching checksum does not establish allocation, address, path or version.
func DecodeExt4Record(superblock, record []byte, options Ext4RecordOptions) (Ext4RecordReport, error) {
	return ext4.DecodeRecord(superblock, record, options)
}

// RawExt4RecordOptions opts into the assumed Linux layout. All addresses
// remain unverified, including explicitly requested classic words.
type RawExt4RecordOptions = ext4.RawOptions
type RawExt4RecordReport = ext4.RawRecord
type RawExt4Details = ext4.RawDetails
type RawExt4Mapping = ext4.RawMapping

// DecodeRawExt4Record decodes just the supplied bytes. No superblock,
// original number, volume feature, allocation or file location is inferred.
func DecodeRawExt4Record(record []byte, options RawExt4RecordOptions) (RawExt4RecordReport, error) {
	return ext4.DecodeRawLinuxRecord(record, options)
}
