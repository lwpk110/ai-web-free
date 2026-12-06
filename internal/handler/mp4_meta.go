package handler

import (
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
