package setting

import (
	"strings"
	"sync/atomic"
)

var CheckSensitiveEnabled = false
var CheckSensitiveOnPromptEnabled = false

// Existing installations keep enforcing their word list until an explicit
// administrator change. The AI reviewer never receives dictionary matches.
var SensitiveWordsWarnOnlyEnabled atomic.Bool

func SensitivePromptMode() string {
	if !ShouldCheckPromptSensitive() {
		return "off"
	}
	if SensitiveWordsWarnOnlyEnabled.Load() {
		return "warn"
	}
	return "enforce"
}

// SensitiveWordsWholeWordEnabled opts ASCII-letter entries into whole-word matching.
// The default retains the existing case-insensitive substring policy.
var SensitiveWordsWholeWordEnabled = false

//var CheckSensitiveOnCompletionEnabled = true

// StopOnSensitiveEnabled 如果检测到敏感词，是否立刻停止生成，否则替换敏感词
var StopOnSensitiveEnabled = true

// StreamCacheQueueLength 流模式缓存队列长度，0表示无缓存
var StreamCacheQueueLength = 0

// SensitiveWords 敏感词
var SensitiveWords []string

func SensitiveWordsToString() string {
	return strings.Join(SensitiveWords, "\n")
}

func SensitiveWordsFromString(s string) {
	SensitiveWords = []string{}
	sw := strings.Split(s, "\n")
	for _, w := range sw {
		w = strings.TrimSpace(w)
		if w != "" {
			SensitiveWords = append(SensitiveWords, w)
		}
	}
}

func ShouldCheckPromptSensitive() bool {
	return CheckSensitiveEnabled && CheckSensitiveOnPromptEnabled
}

//func ShouldCheckCompletionSensitive() bool {
//	return CheckSensitiveEnabled && CheckSensitiveOnCompletionEnabled
//}
