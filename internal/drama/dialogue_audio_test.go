package drama

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestDialogueAudioBuilderMixedFormats(t *testing.T) {
	var mix, first DialogueAudioBuilder
	// 使用不同采样率的已知 PCM 和 MP3，检查拼接没有复用上一段的格式或样本。
	first.pcm = make([]byte, dialogueSampleRate)
	for offset := 0; offset < len(first.pcm); offset += 2 {
		binary.LittleEndian.PutUint16(first.pcm[offset:], 256)
	}
	wav, _, _ := first.WAV()
	if err := mix.Append(DialogueLine{SpeakerID: "a", Text: "第一段。"}, wav); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/dialogue-24khz.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if err := mix.Append(DialogueLine{SpeakerID: "b", Text: "第二段。"}, data); err != nil {
		t.Fatal(err)
	}
	if err := mix.Append(DialogueLine{}, []byte("unsupported")); err == nil {
		t.Fatal("无效音频被接受")
	}
	out, duration, segments := mix.WAV()
	measured, format := ProbeAudioDuration(out)
	if len(segments) != 2 || segments[0].EndMS != 500 || segments[1].StartMS != 500 ||
		segments[1].EndMS <= 600 || segments[1].EndMS > 800 || format != "wav" || measured != duration {
		t.Fatalf("拼接或时长错误：%+v / %.3f / %.3f (%s)", segments, measured, duration, format)
	}
	if binary.LittleEndian.Uint16(out[44:]) != 256 {
		t.Fatal("首段 PCM 样本错误")
	}
	for offset := 44 + dialogueSampleRate; offset < len(out); offset += 2 {
		if binary.LittleEndian.Uint16(out[offset:]) != 0 {
			return
		}
	}
	t.Fatal("第二段 MP3 未写入有效采样")
}
