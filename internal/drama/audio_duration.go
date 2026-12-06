package drama

import (
	"bytes"
	"encoding/binary"
)

// ProbeAudioDuration 使用纯 Go（零 CGO）解析 MP3 / WAV / OGG 音频字节流的真实物理时长（秒）。
// 若无法识别或文件不完整则返回 (0, "")。
func ProbeAudioDuration(data []byte) (float64, string) {
	if len(data) < 12 {
		return 0, ""
	}
	if string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		if dur := probeWAVDuration(data); dur > 0 {
			return dur, "wav"
		}
	}
	if string(data[:4]) == "OggS" {
		if dur := probeOGGDuration(data); dur > 0 {
			return dur, "ogg"
		}
	}
	if dur := probeMP3Duration(data); dur > 0 {
		return dur, "mp3"
	}
	return 0, ""
}

func probeWAVDuration(data []byte) float64 {
	var (
		channels      uint16
		sampleRate    uint32
		byteRate      uint32
		bitsPerSample uint16
		dataSize      uint32
		hasFmt        bool
		hasData       bool
	)

	pos := 12
	for pos+8 <= len(data) {
		chunkID := string(data[pos : pos+4])
		chunkSize := binary.LittleEndian.Uint32(data[pos+4 : pos+8])
		payloadStart := pos + 8
		if payloadStart > len(data) {
			break
		}
		switch chunkID {
		case "fmt ":
			if payloadStart+16 <= len(data) && chunkSize >= 16 {
				channels = binary.LittleEndian.Uint16(data[payloadStart+2 : payloadStart+4])
				sampleRate = binary.LittleEndian.Uint32(data[payloadStart+4 : payloadStart+8])
				byteRate = binary.LittleEndian.Uint32(data[payloadStart+8 : payloadStart+12])
				bitsPerSample = binary.LittleEndian.Uint16(data[payloadStart+14 : payloadStart+16])
				hasFmt = true
			}
		case "data":
			avail := uint32(len(data) - payloadStart)
			if chunkSize > avail {
				dataSize = avail
			} else {
				dataSize = chunkSize
			}
			hasData = true
		}
		if hasFmt && hasData {
			break
		}
		advance := int(chunkSize)
		if advance%2 == 1 {
			advance++
		}
		pos = payloadStart + advance
	}

	if !hasFmt || !hasData || dataSize == 0 {
		return 0
	}
	if byteRate > 0 {
		return float64(dataSize) / float64(byteRate)
	}
	if sampleRate > 0 && channels > 0 && bitsPerSample > 0 {
		denom := float64(sampleRate) * float64(channels) * float64(bitsPerSample) / 8.0
		if denom > 0 {
			return float64(dataSize) / denom
		}
	}
	return 0
}

func probeOGGDuration(data []byte) float64 {
	var (
		sampleRate uint32
		preSkip    uint16
		maxGranule int64
	)

	pos := 0
	for pos+27 <= len(data) {
		if string(data[pos:pos+4]) != "OggS" {
			next := bytes.Index(data[pos+1:], []byte("OggS"))
			if next < 0 {
				break
			}
			pos = pos + 1 + next
			continue
		}
		granule := int64(binary.LittleEndian.Uint64(data[pos+6 : pos+14]))
		numSegs := int(data[pos+26])
		segTableEnd := pos + 27 + numSegs
		if segTableEnd > len(data) {
			break
		}
		bodyLen := 0
		for i := 0; i < numSegs; i++ {
			bodyLen += int(data[pos+27+i])
		}
		bodyStart := segTableEnd
		bodyEnd := bodyStart + bodyLen
		if bodyEnd > len(data) {
			bodyEnd = len(data)
		}
		payload := data[bodyStart:bodyEnd]
		if sampleRate == 0 {
			if len(payload) >= 16 && string(payload[:8]) == "OpusHead" {
				sampleRate = 48000
				preSkip = binary.LittleEndian.Uint16(payload[10:12])
			} else if len(payload) >= 16 && string(payload[:7]) == "\x01vorbis" {
				sampleRate = binary.LittleEndian.Uint32(payload[12:16])
			}
		}
		if granule > maxGranule {
			maxGranule = granule
		}
		pos = bodyEnd
	}

	if sampleRate == 0 || maxGranule <= int64(preSkip) {
		return 0
	}
	return float64(maxGranule-int64(preSkip)) / float64(sampleRate)
}

var mp3BitratesV1L1 = [16]int{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448, 0}
var mp3BitratesV1L2 = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0}
var mp3BitratesV1L3 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
var mp3BitratesV2L1 = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0}
var mp3BitratesV2L23 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}

var mp3SampleRates = [4][4]int{
	{11025, 12000, 8000, 0},  // verBits=0: MPEG 2.5
	{0, 0, 0, 0},             // verBits=1: reserved
	{22050, 24000, 16000, 0}, // verBits=2: MPEG 2
	{44100, 48000, 32000, 0}, // verBits=3: MPEG 1
}

type mp3FrameInfo struct {
	frameLen        int
	sampleRate      int
	samplesPerFrame int
	isMPEG1         bool
	isMono          bool
}

func parseMP3FrameHeader(hdr []byte) (mp3FrameInfo, bool) {
	if len(hdr) < 4 || hdr[0] != 0xFF || (hdr[1]&0xE0) != 0xE0 {
		return mp3FrameInfo{}, false
	}
	verBits := (hdr[1] >> 3) & 0x03
	layerBits := (hdr[1] >> 1) & 0x03
	bitrateIdx := (hdr[2] >> 4) & 0x0F
	srIdx := (hdr[2] >> 2) & 0x03
	padding := int((hdr[2] >> 1) & 0x01)
	chanMode := (hdr[3] >> 6) & 0x03

	if verBits == 1 || layerBits == 0 || bitrateIdx == 0 || bitrateIdx == 15 || srIdx == 3 {
		return mp3FrameInfo{}, false
	}
	sr := mp3SampleRates[verBits][srIdx]
	if sr == 0 {
		return mp3FrameInfo{}, false
	}

	isMPEG1 := verBits == 3
	var bitrate int
	var samplesPerFrame int
	var frameLen int

	switch layerBits {
	case 3: // Layer I
		if isMPEG1 {
			bitrate = mp3BitratesV1L1[bitrateIdx]
		} else {
			bitrate = mp3BitratesV2L1[bitrateIdx]
		}
		samplesPerFrame = 384
		frameLen = (12*bitrate*1000/sr + padding) * 4
	case 2: // Layer II
		if isMPEG1 {
			bitrate = mp3BitratesV1L2[bitrateIdx]
		} else {
			bitrate = mp3BitratesV2L23[bitrateIdx]
		}
		samplesPerFrame = 1152
		frameLen = 144*bitrate*1000/sr + padding
	case 1: // Layer III
		if isMPEG1 {
			bitrate = mp3BitratesV1L3[bitrateIdx]
			samplesPerFrame = 1152
			frameLen = 144*bitrate*1000/sr + padding
		} else {
			bitrate = mp3BitratesV2L23[bitrateIdx]
			samplesPerFrame = 576
			frameLen = 72*bitrate*1000/sr + padding
		}
	}

	if bitrate <= 0 || frameLen < 4 {
		return mp3FrameInfo{}, false
	}
	return mp3FrameInfo{
		frameLen:        frameLen,
		sampleRate:      sr,
		samplesPerFrame: samplesPerFrame,
		isMPEG1:         isMPEG1,
		isMono:          chanMode == 3,
	}, true
}

func probeMP3Duration(data []byte) float64 {
	start := 0
	end := len(data)

	// Skip ID3v2 header if present
	if len(data) >= 10 && string(data[:3]) == "ID3" {
		tagSize := (int(data[6]&0x7F) << 21) | (int(data[7]&0x7F) << 14) | (int(data[8]&0x7F) << 7) | int(data[9]&0x7F)
		start = 10 + tagSize
		if data[5]&0x10 != 0 {
			start += 10
		}
		if start >= end {
			return 0
		}
	}
	// Trim trailing ID3v1 tag if present
	if end-start >= 128 && string(data[end-128:end-125]) == "TAG" {
		end -= 128
	}

	var (
		totalDuration float64
		frameCount    int
		xingDur       float64
	)

	pos := start
	for pos+4 <= end {
		info, ok := parseMP3FrameHeader(data[pos : pos+4])
		if !ok || pos+info.frameLen > end {
			pos++
			continue
		}

		// Require either a consecutive valid sync or end-of-stream on the first frame to prevent false positives.
		if frameCount == 0 && pos+info.frameLen+4 <= end {
			if _, nextOK := parseMP3FrameHeader(data[pos+info.frameLen : pos+info.frameLen+4]); !nextOK {
				pos++
				continue
			}
		}

		isXingFrame := false
		if frameCount == 0 {
			sideInfo := 32
			if info.isMPEG1 && info.isMono {
				sideInfo = 17
			} else if !info.isMPEG1 && !info.isMono {
				sideInfo = 17
			} else if !info.isMPEG1 && info.isMono {
				sideInfo = 9
			}
			xingPos := pos + 4 + sideInfo
			if xingPos+12 <= pos+info.frameLen {
				tag := string(data[xingPos : xingPos+4])
				if tag == "Xing" || tag == "Info" {
					flags := binary.BigEndian.Uint32(data[xingPos+4 : xingPos+8])
					if flags&0x01 != 0 {
						frames := binary.BigEndian.Uint32(data[xingPos+8 : xingPos+12])
						if frames > 0 {
							xingDur = float64(frames) * float64(info.samplesPerFrame) / float64(info.sampleRate)
							isXingFrame = true
						}
					}
				}
			}
			if !isXingFrame && pos+4+32+18 <= pos+info.frameLen && string(data[pos+36:pos+40]) == "VBRI" {
				frames := binary.BigEndian.Uint32(data[pos+50 : pos+54])
				if frames > 0 {
					xingDur = float64(frames) * float64(info.samplesPerFrame) / float64(info.sampleRate)
					isXingFrame = true
				}
			}
		}

		frameCount++
		if !isXingFrame {
			totalDuration += float64(info.samplesPerFrame) / float64(info.sampleRate)
		}
		pos += info.frameLen
	}

	if xingDur > 0 && frameCount <= 2 {
		return xingDur
	}
	if totalDuration > 0 {
		return totalDuration
	}
	return xingDur
}
