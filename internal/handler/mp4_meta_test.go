package handler

import (
	"encoding/binary"
	"testing"
)

func TestValidateMP4BytesRejectsTruncatedMdat(t *testing.T) {
	// Build ftyp (16 bytes) + moov (16 bytes) + mdat header declaring 3609436 bytes, truncated at 64 bytes total.
	buf := make([]byte, 64)
	binary.BigEndian.PutUint32(buf[0:4], 16)
	copy(buf[4:8], "ftyp")
	binary.BigEndian.PutUint32(buf[16:20], 16)
	copy(buf[20:24], "moov")
	binary.BigEndian.PutUint32(buf[32:36], 3609436)
	copy(buf[36:40], "mdat")

	if err := ValidateMP4Bytes(buf); err == nil {
		t.Fatalf("expected ValidateMP4Bytes to reject truncated mdat box")
	}
	if err := ValidateMP4BytesIfBMFF(buf); err == nil {
		t.Fatalf("expected ValidateMP4BytesIfBMFF to reject truncated mdat box")
	}

	// Valid minimal ftyp + moov + mdat
	valid := make([]byte, 48)
	binary.BigEndian.PutUint32(valid[0:4], 16)
	copy(valid[4:8], "ftyp")
	binary.BigEndian.PutUint32(valid[16:20], 16)
	copy(valid[20:24], "moov")
	binary.BigEndian.PutUint32(valid[32:36], 16)
	copy(valid[36:40], "mdat")
	if err := ValidateMP4Bytes(valid); err != nil {
		t.Fatalf("expected valid minimal MP4 to pass, got %v", err)
	}
}
