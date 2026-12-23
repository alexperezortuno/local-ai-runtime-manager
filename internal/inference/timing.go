package inference

import (
	"encoding/json"
	"strings"
)

type Timing struct {
	PromptTokens, CompletionTokens *int
	PromptMS, GenerationMS         *float64
	PromptTPS, GenerationTPS       *float64
}

func ExtractTiming(raw []byte) Timing {
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil {
		return Timing{}
	}
	t := Timing{}
	if usage, ok := root["usage"].(map[string]any); ok {
		t.PromptTokens, t.CompletionTokens = intValue(usage["prompt_tokens"]), intValue(usage["completion_tokens"])
	}
	timing, _ := root["timings"].(map[string]any)
	if timing == nil {
		timing = root
	}
	t.PromptTokens = firstInt(t.PromptTokens, intValue(timing["prompt_n"]))
	t.CompletionTokens = firstInt(t.CompletionTokens, intValue(timing["predicted_n"]))
	t.PromptMS, t.GenerationMS = number(timing["prompt_ms"]), number(timing["predicted_ms"])
	t.PromptTPS, t.GenerationTPS = number(timing["prompt_per_second"]), number(timing["predicted_per_second"])
	return t
}

func (t *Timing) Merge(other Timing) {
	if t.PromptTokens == nil {
		t.PromptTokens = other.PromptTokens
	}
	if t.CompletionTokens == nil {
		t.CompletionTokens = other.CompletionTokens
	}
	if t.PromptMS == nil {
		t.PromptMS = other.PromptMS
	}
	if t.GenerationMS == nil {
		t.GenerationMS = other.GenerationMS
	}
	if t.PromptTPS == nil {
		t.PromptTPS = other.PromptTPS
	}
	if t.GenerationTPS == nil {
		t.GenerationTPS = other.GenerationTPS
	}
}

func intValue(v any) *int {
	n, ok := v.(float64)
	if !ok || n < 0 || n != float64(int(n)) {
		return nil
	}
	i := int(n)
	return &i
}
func firstInt(a, b *int) *int {
	if a != nil {
		return a
	}
	return b
}
func number(v any) *float64 {
	n, ok := v.(float64)
	if !ok || n < 0 {
		return nil
	}
	return &n
}
func ExtractSSETiming(line []byte) Timing {
	s := strings.TrimSpace(string(line))
	if strings.HasPrefix(s, "data:") {
		s = strings.TrimSpace(strings.TrimPrefix(s, "data:"))
	}
	if s == "" || s == "[DONE]" {
		return Timing{}
	}
	return ExtractTiming([]byte(s))
}
