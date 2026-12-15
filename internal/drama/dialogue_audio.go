package drama

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"

	"github.com/hajimehoshi/go-mp3"
)

const (
	dialogueSampleRate = 24000
	maxDialogueSeconds = 180
)

// DialogueAudioBuilder 将各渠道的 PCM WAV 或 MP3 统一为单声道 WAV，保证切换音色时播放器与导出仍使用同一条音轨。
type DialogueAudioBuilder struct {
	pcm      []byte
	segments []DialogueSegment
}

func (b *DialogueAudioBuilder) Append(line DialogueLine, data []byte) error {
	pcm, sampleRate, channels, err := decodeDialoguePCM(data)
	if err != nil {
		return err
	}
	frameBytes := channels * 2
	if sampleRate < 8000 || sampleRate > 192000 || (channels != 1 && channels != 2) || len(pcm) < frameBytes || len(pcm)%frameBytes != 0 {
		return fmt.Errorf("无效的对白音频采样参数")
	}

	frames := len(pcm) / frameBytes
	outputFrames := (int64(frames)*dialogueSampleRate + int64(sampleRate)/2) / int64(sampleRate)
	startFrame := len(b.pcm) / 2
	if outputFrames == 0 || int64(startFrame)+outputFrames > maxDialogueSeconds*dialogueSampleRate {
		return fmt.Errorf("分镜对白音轨长度超出支持范围")
	}
	sample := func(frame int) int64 {
		offset := frame * frameBytes
		value := int64(int16(binary.LittleEndian.Uint16(pcm[offset:])))
		if channels == 2 {
			value = (value + int64(int16(binary.LittleEndian.Uint16(pcm[offset+2:])))) / 2
		}
		return value
	}
	for i := int64(0); i < outputFrames; i++ {
		pos := i * int64(sampleRate)
		left := min(int(pos/dialogueSampleRate), frames-1)
		right := min(left+1, frames-1)
		remainder := pos % dialogueSampleRate
		value := (sample(left)*(dialogueSampleRate-remainder) + sample(right)*remainder) / dialogueSampleRate
		b.pcm = binary.LittleEndian.AppendUint16(b.pcm, uint16(int16(value)))
	}
	endFrame := len(b.pcm) / 2
	toMS := func(frame int) int64 { return (int64(frame)*1000 + dialogueSampleRate/2) / dialogueSampleRate }
	b.segments = append(b.segments, DialogueSegment{DialogueLine: line, StartMS: toMS(startFrame), EndMS: toMS(endFrame)})
	return nil
}

func (b *DialogueAudioBuilder) WAV() ([]byte, float64, []DialogueSegment) {
	header := make([]byte, 44, 44+len(b.pcm))
	copy(header, "RIFF")
	binary.LittleEndian.PutUint32(header[4:], uint32(36+len(b.pcm)))
	copy(header[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 1)
	binary.LittleEndian.PutUint16(header[22:], 1)
	binary.LittleEndian.PutUint32(header[24:], dialogueSampleRate)
	binary.LittleEndian.PutUint32(header[28:], dialogueSampleRate*2)
	binary.LittleEndian.PutUint16(header[32:], 2)
	binary.LittleEndian.PutUint16(header[34:], 16)
	copy(header[36:], "data")
	binary.LittleEndian.PutUint32(header[40:], uint32(len(b.pcm)))
	return append(header, b.pcm...), float64(len(b.pcm)/2) / dialogueSampleRate, b.segments
}

func decodeDialoguePCM(data []byte) ([]byte, int, int, error) {
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		return decodeDialogueWAV(data[12:])
	}
	decoder, err := mp3.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("无法读取 MP3 音频：%w", err)
	}
	rate := decoder.SampleRate()
	limit := int64(rate) * 4 * maxDialogueSeconds
	pcm, err := io.ReadAll(io.LimitReader(decoder, limit+1))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("无法解码 MP3 音频：%w", err)
	}
	if int64(len(pcm)) > limit {
		return nil, 0, 0, fmt.Errorf("单段对白音轨超过时长限制")
	}
	return pcm, rate, 2, nil
}

func decodeDialogueWAV(chunks []byte) ([]byte, int, int, error) {
	var pcm []byte
	var rate, channels int
	for len(chunks) >= 8 {
		size := uint64(binary.LittleEndian.Uint32(chunks[4:8]))
		if size > uint64(len(chunks)-8) {
			return nil, 0, 0, fmt.Errorf("WAV 数据块不完整")
		}
		payload := chunks[8 : 8+int(size)]
		switch string(chunks[:4]) {
		case "fmt ":
			if len(payload) < 16 || binary.LittleEndian.Uint16(payload) != 1 || binary.LittleEndian.Uint16(payload[14:]) != 16 {
				return nil, 0, 0, fmt.Errorf("仅支持 16 位 PCM WAV")
			}
			channels = int(binary.LittleEndian.Uint16(payload[2:]))
			rate = int(binary.LittleEndian.Uint32(payload[4:]))
		case "data":
			pcm = payload
		}
		next := 8 + int(size)
		if size%2 != 0 && next < len(chunks) {
			next++
		}
		chunks = chunks[next:]
	}
	return pcm, rate, channels, nil
}
