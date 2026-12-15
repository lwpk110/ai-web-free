package drama

import (
	"fmt"
	"math"
	"strings"
	"unicode"
)

// SubtitleCue 的时间基于整集时间轴，精度为毫秒。
type SubtitleCue struct {
	ShotID    string `json:"shot_id"`
	SpeakerID string `json:"speaker_id,omitempty"`
	StartMS   int64  `json:"start_ms"`
	EndMS     int64  `json:"end_ms"`
	Text      string `json:"text"`
}

const subtitleTimingVersion = 1

func splitSubtitleSentences(text string) []string {
	runes := []rune(strings.ReplaceAll(text, "\r\n", "\n"))
	var sentences []string
	start := 0
	emit := func(end int) {
		if s := strings.TrimSpace(string(runes[start:end])); s != "" {
			sentences = append(sentences, s)
		}
	}
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\n' || r == '\r' {
			emit(i)
			start = i + 1
			continue
		}
		if !strings.ContainsRune("。！？!?…．.", r) {
			continue
		}
		// 英文句点后接字母或数字时保留词内句点及小数。
		if r == '.' && i+1 < len(runes) && runes[i+1] <= unicode.MaxASCII &&
			(unicode.IsLetter(runes[i+1]) || unicode.IsDigit(runes[i+1])) {
			continue
		}
		for i+1 < len(runes) && strings.ContainsRune("。！？!?…．.”’」』）】)\"]", runes[i+1]) {
			i++
		}
		emit(i + 1)
		start = i + 1
	}
	emit(len(runes))
	return sentences
}

func shotSubtitleCues(shot ShotSpec, startSec, endSec, spokenSec float64) []SubtitleCue {
	lines := splitSubtitleSentences(shot.Dialogue)
	if len(lines) == 0 {
		return nil
	}
	if spokenSec > 0 {
		endSec = math.Min(endSec, startSec+spokenSec)
	}
	start := int64(math.Round(startSec * 1000))
	end := int64(math.Round(endSec * 1000))
	if end <= start {
		return nil
	}
	span := end - start
	// 极短音频合并末尾句子，确保导出至少有一毫秒的可用区间。
	if span < int64(len(lines)) {
		last := int(span) - 1
		lines[last] = strings.Join(lines[last:], " ")
		lines = lines[:last+1]
	}
	weights := make([]int64, len(lines))
	var total int64
	for i, line := range lines {
		for _, r := range line {
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				weights[i]++
			}
		}
		weights[i] = max(weights[i], 1)
		total += weights[i]
	}

	cues := make([]SubtitleCue, 0, len(lines))
	cursor, cumulative := start, int64(0)
	budget := span - int64(len(lines))
	for i, line := range lines {
		cumulative += weights[i]
		boundary := start + int64(i+1) + int64(math.Round(float64(budget)*float64(cumulative)/float64(total)))
		cues = append(cues, SubtitleCue{ShotID: shot.ID, SpeakerID: shot.SpeakerID, StartMS: cursor, EndMS: boundary, Text: line})
		cursor = boundary
	}
	return cues
}

func subtitlesSRT(cues []SubtitleCue) string {
	var output strings.Builder
	for i, cue := range cues {
		if i > 0 {
			output.WriteByte('\n')
		}
		fmt.Fprintf(&output, "%d\n%s --> %s\n%s\n", i+1, formatSRTTime(cue.StartMS), formatSRTTime(cue.EndMS), cue.Text)
	}
	return output.String()
}
