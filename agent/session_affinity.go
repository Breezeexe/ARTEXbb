package agent

import "github.com/Autumn-27/artex/llmpolicy"

func (c Config) CachePolicy() (llmpolicy.Policy, error) {
	return llmpolicy.Resolve("", string(FormatCodex), "", llmpolicy.Options{SessionHeaderMode: llmpolicy.Off, SessionRecoveryMode: llmpolicy.Off, PromptCacheKeyMode: llmpolicy.Off})
}
