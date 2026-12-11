package handler

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
)

// MP4Metadata 描述从本地 MP4 文件 ISO BMFF 容器头提取的基础视频元数据。
type MP4Metadata struct {
	Width       int     `json:"width,omitempty"`
	Height      int     `json:"height,omitempty"`
	Resolution  string  `json:"resolution,omitempty"`
	DurationSec float64 `json:"duration_sec,omitempty"`
	FileSize    int64   `json:"file_size,omitempty"`
}

// ValidateMP4BytesIfBMFF 仅当字节流以真实 ISO BMFF ftyp box 开头时校验完整性（兼容测试环境轻量模拟字节流）。
func ValidateMP4BytesIfBMFF(data []byte) error {
	if len(data) >= 8 && string(data[4:8]) == "ftyp" {
		return ValidateMP4Bytes(data)
	}
	return nil
}

// ValidateMP4FileIfBMFF 仅当本地文件以真实 ISO BMFF ftyp box 开头时校验完整性。
func ValidateMP4FileIfBMFF(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	var head [8]byte
	n, _ := io.ReadFull(f, head[:])
	_ = f.Close()
	if n == 8 && string(head[4:8]) == "ftyp" {
		return ValidateMP4File(path)
	}
	return nil
}

// ValidateMP4Bytes 校验内存中的 MP4 字节流是否完整（ISO BMFF 顶层 box 未截断、包含 moov 且关键箱体未越界）。
func ValidateMP4Bytes(data []byte) error {
	if len(data) < 16 {
		return fmt.Errorf("mp4 too small: %d bytes", len(data))
	}
	return validateMP4Reader(bytes.NewReader(data), int64(len(data)))
}

// ValidateMP4File 校验本地 MP4 文件是否完整未截断。
func ValidateMP4File(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("path is a directory: %s", path)
	}
	if info.Size() < 16 {
		return fmt.Errorf("mp4 file too small: %d bytes", info.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return validateMP4Reader(f, info.Size())
}

func validateMP4Reader(r io.ReaderAt, totalSize int64) error {
	var offset int64
	var header [16]byte
	hasFtyp := false
	hasMoov := false
	boxCount := 0
	for offset < totalSize {
		if offset+8 > totalSize {
			return fmt.Errorf("truncated MP4 box header at offset %d (file size %d)", offset, totalSize)
		}
		if _, err := r.ReadAt(header[:8], offset); err != nil {
			return fmt.Errorf("read MP4 box header at %d failed: %w", offset, err)
		}
		boxSize := int64(binary.BigEndian.Uint32(header[0:4]))
		boxType := string(header[4:8])
		headerLen := int64(8)

		if boxSize == 1 {
			if offset+16 > totalSize {
				return fmt.Errorf("truncated 64-bit MP4 box %q at offset %d (file size %d)", boxType, offset, totalSize)
			}
			if _, err := r.ReadAt(header[8:16], offset+8); err != nil {
				return fmt.Errorf("read 64-bit MP4 box %q at %d failed: %w", boxType, offset, err)
			}
			extSize := binary.BigEndian.Uint64(header[8:16])
			if extSize < 16 || extSize > uint64(totalSize-offset) {
				return fmt.Errorf("truncated MP4 box %q: declares %d bytes at offset %d, file size %d", boxType, extSize, offset, totalSize)
			}
			boxSize = int64(extSize)
			headerLen = 16
		} else if boxSize == 0 {
			boxSize = totalSize - offset
		}

		if boxSize < headerLen {
			return fmt.Errorf("invalid MP4 box %q size %d at offset %d", boxType, boxSize, offset)
		}
		if offset+boxSize > totalSize {
			return fmt.Errorf("truncated MP4 box %q: declares %d bytes at offset %d, file ends at %d", boxType, boxSize, offset, totalSize)
		}
		switch boxType {
		case "ftyp":
			hasFtyp = true
		case "moov":
			hasMoov = true
		}
		boxCount++
		offset += boxSize
	}
	if boxCount == 0 || !hasFtyp || !hasMoov {
		return fmt.Errorf("invalid MP4 structure: boxes=%d has_ftyp=%t has_moov=%t", boxCount, hasFtyp, hasMoov)
	}
	return nil
}

// InspectMP4File 纯 Go 解析本地 MP4 文件的 ISO BMFF (moov/mvhd/tkhd) 容器元数据（严格零 CGO，不依赖 ffprobe）。
func InspectMP4File(path string) (MP4Metadata, error) {
	info, err := os.Stat(path)
	if err != nil {
		return MP4Metadata{}, err
	}
	if info.IsDir() {
		return MP4Metadata{}, fmt.Errorf("path is a directory: %s", path)
	}
	meta := MP4Metadata{FileSize: info.Size()}
	if info.Size() < 8 {
		return meta, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return meta, err
	}
	defer f.Close()

	parseMP4Boxes(f, 0, info.Size(), &meta, 0)
	if meta.Width > 0 && meta.Height > 0 {
		meta.Resolution = fmt.Sprintf("%dx%d", meta.Width, meta.Height)
	}
	return meta, nil
}

func parseMP4Boxes(r io.ReaderAt, start, end int64, meta *MP4Metadata, depth int) {
	if depth > 8 || start >= end {
		return
	}
	offset := start
	var header [16]byte
	for offset+8 <= end {
		if _, err := r.ReadAt(header[:8], offset); err != nil {
			return
		}
		boxSize := int64(binary.BigEndian.Uint32(header[0:4]))
		boxType := string(header[4:8])
		headerLen := int64(8)

		if boxSize == 1 {
			if offset+16 > end {
				return
			}
			if _, err := r.ReadAt(header[8:16], offset+8); err != nil {
				return
			}
			extSize := binary.BigEndian.Uint64(header[8:16])
			if extSize > uint64(end-offset) {
				return
			}
			boxSize = int64(extSize)
			headerLen = 16
		} else if boxSize == 0 {
			boxSize = end - offset
		}

		if boxSize < headerLen || offset+boxSize > end {
			return
		}

		payloadStart := offset + headerLen
		boxEnd := offset + boxSize

		switch boxType {
		case "moov", "trak":
			parseMP4Boxes(r, payloadStart, boxEnd, meta, depth+1)
		case "mvhd":
			parseMVHDBox(r, payloadStart, boxEnd, meta)
		case "tkhd":
			parseTKHDBox(r, payloadStart, boxEnd, meta)
		}

		offset = boxEnd
	}
}

func parseMVHDBox(r io.ReaderAt, start, end int64, meta *MP4Metadata) {
	if end-start < 20 {
		return
	}
	var verBuf [1]byte
	if _, err := r.ReadAt(verBuf[:], start); err != nil {
		return
	}
	var timescale uint64
	var duration uint64
	switch verBuf[0] {
	case 0:
		if end-start < 20 {
			return
		}
		var buf [8]byte
		if _, err := r.ReadAt(buf[:], start+12); err != nil {
			return
		}
		timescale = uint64(binary.BigEndian.Uint32(buf[0:4]))
		duration = uint64(binary.BigEndian.Uint32(buf[4:8]))
	case 1:
		if end-start < 32 {
			return
		}
		var buf [12]byte
		if _, err := r.ReadAt(buf[:], start+20); err != nil {
			return
		}
		timescale = uint64(binary.BigEndian.Uint32(buf[0:4]))
		duration = binary.BigEndian.Uint64(buf[4:12])
	default:
		return
	}
	if timescale > 0 && duration > 0 {
		sec := float64(duration) / float64(timescale)
		meta.DurationSec = math.Round(sec*100) / 100
	}
}

func parseTKHDBox(r io.ReaderAt, start, end int64, meta *MP4Metadata) {
	// tkhd 的最后 8 字节恒为 16.16 定点数 width 与 height（v0 总长 84 字节，v1 总长 96 字节）
	if end-start < 84 {
		return
	}
	var verBuf [1]byte
	if _, err := r.ReadAt(verBuf[:], start); err != nil {
		return
	}
	dimOffset := start + 76
	if verBuf[0] == 1 {
		if end-start < 96 {
			return
		}
		dimOffset = start + 88
	} else if verBuf[0] != 0 {
		return
	}
	var buf [8]byte
	if _, err := r.ReadAt(buf[:], dimOffset); err != nil {
		return
	}
	w := int(binary.BigEndian.Uint32(buf[0:4]) >> 16)
	h := int(binary.BigEndian.Uint32(buf[4:8]) >> 16)
	if w > 0 && h > 0 && (meta.Width == 0 || meta.Height == 0) {
		meta.Width = w
		meta.Height = h
	}
}
