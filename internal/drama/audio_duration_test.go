package drama

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func buildSyntheticWAV(sampleRate, channels, bitsPerSample int, durationSec float64) []byte {
	numSamples := int(math.Round(float64(sampleRate) * durationSec))
	bytesPerSample := bitsPerSample / 8
	dataSize := numSamples * channels * bytesPerSample
	buf := &bytes.Buffer{}
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*channels*bytesPerSample))
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels*bytesPerSample))
	_ = binary.Write(buf, binary.LittleEndian, uint16(bitsPerSample))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	buf.Write(make([]byte, dataSize))
	return buf.Bytes()
}

// buildSyntheticCBRMP3 constructs valid MPEG1 Layer III 128kbps 44100Hz frames (each 417 bytes, 1152 samples = ~26.122ms).
func buildSyntheticCBRMP3(frames int, withID3 bool) []byte {
	buf := &bytes.Buffer{}
	if withID3 {
		// Minimal 10-byte ID3v2.3 header with 10-byte payload
		buf.Write([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 10})
		buf.Write(make([]byte, 10))
	}
	// Header: 0xFF 0xFB (MPEG1, Layer III, no CRC), 0x90 (128kbps=idx 9, 44100Hz=idx 0, pad=0), 0x00 (stereo)
	// Frame size = 144 * 128000 / 44100 = 417 bytes
	frame := make([]byte, 417)
	frame[0] = 0xFF
	frame[1] = 0xFB
	frame[2] = 0x90
	frame[3] = 0x00
	for i := 0; i < frames; i++ {
		buf.Write(frame)
	}
	return buf.Bytes()
}

func buildSyntheticXingMP3(declaredFrames uint32) []byte {
	frame := make([]byte, 417)
	frame[0] = 0xFF
	frame[1] = 0xFB
	frame[2] = 0x90
	frame[3] = 0x00
	// MPEG1 stereo -> Xing at 4 + 32 = 36
	copy(frame[36:40], "Xing")
	binary.BigEndian.PutUint32(frame[40:44], 0x01) // frames flag
	binary.BigEndian.PutUint32(frame[44:48], declaredFrames)
	return frame
}

func TestProbeAudioDurationWAV(t *testing.T) {
	expected := 3.25
	wav := buildSyntheticWAV(24000, 1, 16, expected)
	dur, format := ProbeAudioDuration(wav)
	if format != "wav" {
		t.Fatalf("expected format wav, got %q", format)
	}
	if math.Abs(dur-expected) >= 0.05 {
		t.Fatalf("WAV duration %.4fs differs too much from expected %.4fs", dur, expected)
	}
}

func TestProbeAudioDurationCBRMP3(t *testing.T) {
	// 150 frames * 1152 / 44100 = 3.918367s
	frames := 150
	expected := float64(frames*1152) / 44100.0
	mp3 := buildSyntheticCBRMP3(frames, true)
	dur, format := ProbeAudioDuration(mp3)
	if format != "mp3" {
		t.Fatalf("expected format mp3, got %q", format)
	}
	if math.Abs(dur-expected) >= 0.05 {
		t.Fatalf("MP3 duration %.4fs differs too much from expected %.4fs", dur, expected)
	}
}

func TestProbeAudioDurationXingMP3(t *testing.T) {
	declared := uint32(200)
	expected := float64(declared*1152) / 44100.0
	mp3 := buildSyntheticXingMP3(declared)
	dur, format := ProbeAudioDuration(mp3)
	if format != "mp3" {
		t.Fatalf("expected format mp3, got %q", format)
	}
	if math.Abs(dur-expected) >= 0.05 {
		t.Fatalf("Xing MP3 duration %.4fs differs too much from expected %.4fs", dur, expected)
	}
}

func TestProbeAudioDurationInvalid(t *testing.T) {
	dur, format := ProbeAudioDuration([]byte("not an audio stream"))
	if dur != 0 || format != "" {
		t.Fatalf("expected (0, \"\"), got (%f, %q)", dur, format)
	}
}
